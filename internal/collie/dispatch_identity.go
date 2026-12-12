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
	Sources        map[string]string `json:"sources"`
}

func profileVersion(r RoleProfile) string {
	b, _ := json.Marshal(r)
	return hashToken(string(b))[:16]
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
