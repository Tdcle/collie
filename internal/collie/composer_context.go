package collie

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Workspace selection uses exact IDs. Only the wire value "hub" maps to
// the empty local ID. An empty selection must never become a local pin.
func (s *Server) workspaceMachines() map[string]Machine {
	machines := make(map[string]Machine)
	for _, m := range s.allMachines() {
		machines[m.ID] = m
	}
	return machines
}

func workspaceTarget(machines map[string]Machine, machine, cwd string) (Machine, string) {
	if machine == "" || machine == "auto" || cwd != strings.TrimSpace(cwd) || strings.IndexFunc(cwd, unicode.IsControl) >= 0 {
		return Machine{}, "invalid_request"
	}
	if machine == "hub" {
		machine = ""
	}
	m, ok := machines[machine]
	if !ok {
		return Machine{}, "invalid_request"
	}
	if !m.Online {
		return Machine{}, "machine_offline"
	}
	if projectPathKey(cwd, m.Home, m.windowsProjectPath(cwd)) == "" {
		return Machine{}, "invalid_request"
	}
	return m, ""
}

func validComposerBranch(name string) bool {
	if reservedBranchName(name) {
		return false
	}
	if strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.Contains(name, "..") || strings.Contains(name, "//") {
		return false
	}
	for _, r := range name {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) || strings.ContainsRune("~^:?*[\\", r) {
			return false
		}
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || strings.HasPrefix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return false
		}
	}
	return true
}

// Resolve pins against a single snapshot, without adding inferred fields to
// the request used for the chat receipt or changing attachment ownership.
func (s *Server) resolveComposerContext(body chatRequest) (string, []*Project, error) {
	projects := s.projectsSnapshot()
	machines := s.workspaceMachines()
	matchedProjs := matchProjectsInText(projects, body.Text)
	text := matchedProjectHint(matchedProjs, machines)
	machine := strings.TrimSpace(body.Machine)
	cwd, repo, branch := body.Cwd, body.GitHubRepo, body.Branch
	if branch != "" && !validComposerBranch(branch) {
		return "", nil, errors.New("分支名格式无效，请重新选择")
	}
	var project *Project
	if body.ProjectID != "" {
		for _, p := range projects {
			if p.ID == body.ProjectID {
				project = p
				break
			}
		}
		if project == nil {
			return "", nil, errors.New("找不到所选项目，请重新选择")
		}
		target := firstNonEmpty(project.Machine, "hub")
		if machine != "" && machine != target {
			return "", nil, errors.New("所选机器与项目不一致，请重新选择")
		}
		if repo != "" && !strings.EqualFold(repo, project.GitHubRepo) {
			return "", nil, errors.New("GitHub 仓库与项目绑定不一致，请刷新项目")
		}
		machine, cwd, repo = target, project.Cwd, project.GitHubRepo
	}
	if repo != "" && !validGithubRepo(repo) {
		return "", nil, errors.New("GitHub 仓库名应为 owner/repo")
	}
	if branch != "" && project == nil && cwd == "" && repo == "" {
		return "", nil, errors.New("指定分支时必须先选择项目、本地目录或 GitHub 仓库")
	}

	var hint []string
	switch {
	case project == nil && repo != "":
		if cwd != "" || machine != "" && machine != "auto" {
			return "", nil, errors.New("仅远端仓库不能指定本地机器或目录，请选择已绑定项目")
		}
		remoteCtx := "github_repo=" + repo
		if branch != "" {
			remoteCtx += ", branch=" + branch
		}
		text += "\n\n[Composer context (Tier 2, unless explicitly overridden by the message in Tier 1): " + remoteCtx + ". Remote only, no local workspace. Do not assume a checkout.]"
	case project != nil || cwd != "":
		if machine == "" || machine == "auto" {
			return "", nil, errors.New("临时目录必须指定机器，Hub 请传 hub")
		}
		m, code := workspaceTarget(machines, machine, cwd)
		if code == "machine_offline" {
			return "", nil, fmt.Errorf("所选机器 %q 已离线，请重新连接", machine)
		}
		if code != "" {
			return "", nil, errors.New("机器不存在或目录格式无效，请选择目标机器上的绝对路径或主目录")
		}
		pin := fmt.Sprintf("--machine %s --cwd %q", machine, cwd)
		if project != nil {
			if body.Cwd != "" && (strings.IndexFunc(body.Cwd, unicode.IsControl) >= 0 ||
				m.registeredProjectKey(body.Cwd) != m.registeredProjectKey(cwd)) {
				return "", nil, errors.New("所选目录与项目不一致，请重新选择")
			}
			pin = "--project-id " + project.ID + " " + pin
			if repo != "" {
				pin += ", github_repo=" + repo
			}
		}
		if branch != "" {
			pin += ", branch=" + branch
		}
		text += "\n\n[Composer context (Tier 2, unless explicitly overridden by the message in Tier 1): pin " + pin + ". If unavailable, tell the human. Never silently switch machines.]"
	case machine != "" && machine != "auto":
		// Legacy one-off machine selection accepts display names and local.
		if id := s.machineByName(machine); id != "" {
			hint = append(hint, "--machine "+id)
		} else if machine == "local" || machine == "hub" {
			hint = append(hint, "--machine hub")
		}
	}

	rawKind := normSessionKind(body.Kind)
	if rawKind == "agy" {
		rawKind = "antigravity"
	}
	if kinds[rawKind] != "" {
		hint = append(hint, "--kind "+rawKind)
	}
	if m := strings.TrimSpace(body.Model); m != "" && modelNameRe.MatchString(m) {
		hint = append(hint, "--model "+m)
	}
	if ef := strings.TrimSpace(body.Effort); ef != "" && modelNameRe.MatchString(ef) {
		hint = append(hint, "--effort "+ef)
	}
	if len(hint) > 0 {
		text += "\n\n[One-off dispatch target selected in composer (Tier 3): spawn with " + strings.Join(hint, " ") + " where compatible with the explicit message (Tier 1) and composer context (Tier 2).]"
	}
	return text, matchedProjs, nil
}

func matchedProjectHint(matchedProjs []*Project, machines map[string]Machine) string {
	// Tier 1: Surface matched sidebar projects directly in the trigger so Collie
	// immediately knows which computer and directory hold the project named in text.
	if len(matchedProjs) == 0 {
		return ""
	}
	var pLines []string
	for _, p := range matchedProjs {
		mid := p.Machine
		mName, mState := "hub", "online"
		if m, ok := machines[mid]; ok {
			mName = m.Name
			if !m.Local && !m.Online {
				mState = "offline"
			} else if m.Local && !m.Online && len(m.Agents) == 0 {
				mState = "relay-only"
			}
		} else if mid != "" {
			mName, mState = mid, "offline"
		}
		mid = firstNonEmpty(mid, "hub")
		line := fmt.Sprintf("- %q: machine=%s (%s, %s), cwd=%q --project-id %s", p.Name, mid, mName, mState, p.Cwd, p.ID)
		if p.Kind != "" {
			line += ", default_agent=" + p.Kind
		}
		pLines = append(pLines, line)
	}
	return "\n\n[Project context matched from sidebar (Tier 1 — if the human is referring to this project, dispatch to its computer and cwd):\n" + strings.Join(pLines, "\n") + "]"
}
