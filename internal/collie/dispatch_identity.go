package collie

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

const identityCap = "identity:v1"

// Frozen at dispatch, including the distinction between omitted flags and
// explicit empty values. New nodes receive it inside the immutable command.
type dispatchIdentity struct {
	ProjectID      string            `json:"project_id,omitempty"`
	Machine        string            `json:"machine"`
	Cwd            string            `json:"cwd"`
	Profile        string            `json:"profile,omitempty"`
	ProfileVersion string            `json:"profile_version,omitempty"`
	Sources        map[string]string `json:"sources,omitempty"`
}

func profileVersion(r RoleProfile) string {
	b, _ := json.Marshal(r)
	return hashToken(string(b))[:16]
}

// parseRolePermissionCeiling parses a comma- or whitespace-separated
// RoleProfile.PermissionCeiling string into deduplicated lowercase tokens.
func parseRolePermissionCeiling(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' }) {
		p := strings.ToLower(strings.TrimSpace(part))
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// isReadOnlyCeiling reports whether a non-empty permission ceiling restricts
// the worker strictly to read/inspection operations.
func isReadOnlyCeiling(ceiling []string) bool {
	if len(ceiling) == 0 {
		return false
	}
	for _, raw := range ceiling {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "read", "read-only", "readonly", "inspect", "review", "search":
		default:
			return false
		}
	}
	return true
}

// effectivePermissionCeiling combines a role's permission ceiling and sandbox
// with any existing contract permission ceiling, keeping the stricter bound.
func effectivePermissionCeiling(roleSandbox string, roleCeiling, contractCeiling []string) []string {
	norm := func(list []string) []string {
		seen := make(map[string]bool, len(list))
		out := make([]string, 0, len(list))
		for _, item := range list {
			p := strings.ToLower(strings.TrimSpace(item))
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
		return out
	}
	rc := norm(roleCeiling)
	if len(rc) == 0 && strings.EqualFold(strings.TrimSpace(roleSandbox), "read-only") {
		rc = []string{"read"}
	}
	cc := norm(contractCeiling)
	switch {
	case len(rc) == 0:
		return cc
	case len(cc) == 0:
		return rc
	case isReadOnlyCeiling(rc):
		return rc
	case isReadOnlyCeiling(cc):
		return cc
	default:
		// Intersect when both ceilings are specified; fall back to role ceiling if disjoint.
		inCC := make(map[string]bool, len(cc))
		for _, p := range cc {
			inCC[p] = true
		}
		var inter []string
		for _, p := range rc {
			if inCC[p] {
				inter = append(inter, p)
			}
		}
		if len(inter) > 0 {
			return inter
		}
		return rc
	}
}

// resolveDriverSandboxCeiling hard-maps RoleProfile sandbox and
// DispatchContract.PermissionCeiling into driver OpenSpec parameters.
func resolveDriverSandboxCeiling(driver, roleSandbox, requestedMode string, ceiling []string) (sandbox, approvalPolicy, mode string, err error) {
	mode = requestedMode
	want := strings.ToLower(strings.TrimSpace(roleSandbox))
	if isReadOnlyCeiling(ceiling) {
		want = "read-only"
	}
	switch want {
	case "", "danger-full-access":
		return "danger-full-access", "never", mode, nil
	case "read-only":
		switch driver {
		case appDriver:
			return "read-only", "never", mode, nil
		case acpDriver:
			if m := strings.TrimSpace(mode); m != "" && !strings.EqualFold(m, "plan") {
				return "", "", "", fmt.Errorf("read-only sandbox ceiling conflicts with --mode %q (only \"plan\" is allowed)", mode)
			}
			return "read-only", "on-request", "plan", nil
		default:
			return "", "", "", fmt.Errorf("%s cannot enforce read-only sandbox ceiling", driver)
		}
	case "workspace-write", "sandbox":
		switch driver {
		case appDriver:
			return "workspace-write", "never", mode, nil
		case acpDriver:
			return "sandbox", "on-request", mode, nil
		default:
			return "", "", "", fmt.Errorf("%s cannot enforce %s sandbox ceiling", driver, want)
		}
	default:
		return "", "", "", fmt.Errorf("unsupported sandbox ceiling %q", want)
	}
}

func (s *Server) dispatchProject(taskID, projectID, cwd, brief string, machine *string) (*Project, error) {
	all := s.snapshotProjects()
	if taskID != "" {
		t, e := s.sup.ledger.GetTask(taskID)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if t.ProjectID != "" {
			if projectID != "" && projectID != t.ProjectID {
				return nil, errors.New("project differs from task")
			}
			projectID = t.ProjectID
		}
	}
	if len(all) == 0 && projectID == "" {
		return nil, nil
	}
	pinned := machine != nil && *machine != "auto"
	target := ""
	if pinned {
		target = s.machineByName(*machine)
	}
	machines := map[string]Machine{}
	for _, m := range s.allMachines() {
		machines[m.ID] = m
	}
	var matches []*Project
	nearest := math.MaxInt
	for _, p := range all {
		if pinned && target != p.Machine {
			continue
		}
		if projectID != "" {
			if p.ID != projectID {
				continue
			}
			if cwd != "" && p.rootDistance(cwd, machines[p.Machine]) == math.MaxInt {
				return nil, fmt.Errorf("cwd outside project %s", projectID)
			}
			return p, nil
		}
		if cwd != "" {
			d := p.rootDistance(cwd, machines[p.Machine])
			if d == math.MaxInt || d > nearest {
				continue
			}
			if d < nearest {
				matches = nil
				nearest = d
			}
			matches = append(matches, p)
		}
	}
	if projectID != "" {
		return nil, fmt.Errorf("project %q unavailable on selected machine", projectID)
	}
	if len(matches) == 0 && cwd == "" {
		for _, p := range matchProjectsInText(all, brief) {
			if !pinned || p.Machine == target {
				matches = append(matches, p)
			}
		}
	}
	if len(matches) > 1 {
		var choices []string
		for _, p := range matches {
			choices = append(choices, fmt.Sprintf("--project-id %s --machine %s --cwd %q", p.ID, firstNonEmpty(p.Machine, "hub"), p.Cwd))
		}
		sort.Strings(choices)
		return nil, fmt.Errorf("ambiguous project, select one: %s", strings.Join(choices, " | "))
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}
