package collie

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// herdr can see an idle Codex TUI before its workspace has been resolved.
// /status is a local TUI command. A session ID in its response confirms
// initialization even on versions which only give herdr a session at turn one.
var codexStatusSession = regexp.MustCompile(`(?i)(?:session|会话)(?:\s+id)?\s*[:：]\s*` + uuidRe.String())

var startupErrorLine = regexp.MustCompile(`(?im)^\s*(?:[│■⚠✗✘]\s*)?(?:error\s*:|fatal(?:\s+error)?\s*:|panic:)[^\r\n]*`)

var shellProfileNoise = regexp.MustCompile(`(?i)^(?:(?:-?bash|zsh|sh):.*\b(?:dircolors|compinit|starship|oh-my-posh|mesg|tput)\b|(?:oh-my-posh|Set-PSReadLineOption)\s*:)`)
var loginChooser = regexp.MustCompile(`(?im)^\s*(?:select (?:a )?(?:login|auth) method|sign in to (?:codex|claude|gemini)|sign in with chatgpt)\s*[:.]?\s*$`)
var loginChoice = regexp.MustCompile(`(?im)^\s*[›❯>]?\s*(?:\d+[.)]\s*)?(?:sign in with api key|(?:use|enter) (?:an? |gemini )?api key|login with google|google oauth)\s*$`)

func startupLoginWall(screen string) string {
	if why := nativeScreenStop("codex", screen); strings.Contains(why, "重新登录") {
		return why
	}
	visible := strings.Join(diagnosticLines(screen), "\n")
	if loginChooser.MatchString(visible) && loginChoice.MatchString(visible) && !screenLooksActivelyWorking(visible) {
		return "请在这台电脑上重新登录 Codex"
	}
	return ""
}

func startupFailure(screen string) string {
	var why string
	for _, line := range diagnosticLines(screen) {
		l := strings.TrimSpace(line)
		if shellProfileNoise.MatchString(l) {
			continue
		}
		if idleFooterLineRe.MatchString(l) || activeInterruptCueRe.MatchString(l) || strings.HasPrefix(l, "OpenAI Codex") {
			why = ""
			continue
		}
		if m := startupErrorLine.FindString(l); m != "" {
			why = strings.TrimSpace(m)
		}
	}
	return why
}

func routingTimeout(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "workspace routing discovery timed out") ||
		(strings.Contains(s, "account/read failed") && strings.Contains(s, "timed out"))
}

func (sp *Super) waitCodexSession(parent context.Context, pane string) error {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	statusSent := false
	var previousWall string
	for {
		var info struct {
			Agent Agent `json:"agent"`
		}
		err := sp.s.herdr.Call(ctx, "agent.get", map[string]any{"target": pane}, &info)
		a := info.Agent
		screen, readErr := sp.s.herdr.Read(ctx, pane, "recent_unwrapped", "text", 60)
		if readErr == nil {
			wall := startupLoginWall(screen.Text)
			if wall != "" && wall == previousWall {
				return errors.New(wall)
			}
			previousWall = wall
			if wall != "" {
				goto wait
			}
			// A brand-new pane can still show its shell launcher while the
			// agent is registering. PowerShell's "-ErrorAction" is not stderr.
			if why := startupFailure(screen.Text); why != "" && (routingTimeout(why) || err != nil || deref(a.Agent) == "") {
				return errors.New(why)
			}
		}
		if readErr != nil {
			previousWall = ""
		}
		if err == nil && deref(a.Agent) == "codex" {
			switch a.AgentStatus {
			case "blocked":
				sp.trustOwnDir(ctx, pane)
			case "idle", "done":
				if (a.Session != nil && a.Session.Value != "") || (statusSent && codexStatusSession.MatchString(screen.Text)) {
					return nil
				}
				if !statusSent {
					// Use the agent RPC only; never write a slash command into a shell.
					// A transport error is ambiguous: wait for evidence instead of resending.
					if err := sp.s.herdr.unlockCodexPane(ctx, pane); err == nil {
						err = sp.s.herdr.Call(ctx, "agent.prompt", map[string]any{"target": pane, "text": "/status"}, nil)
						var he *HerdrError
						statusSent = !(errors.As(err, &he) && (he.Code == "agent_not_ready" || he.Code == "agent_blocked" || he.Code == "agent_not_found"))
					}
				}
			}
		}
	wait:
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待 Codex 工作区就绪超时（未投递任务）: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

// Only retry a confirmed cold-start routing timeout, before any task is sent.
// Close the exact workspace first so two attempts cannot own the same task.
func (sp *Super) startBrain(ctx context.Context, machine, kind, name, cwd, label string, args []string) (string, error) {
	for attempt := 0; ; attempt++ {
		pane, ws, err := sp.s.startAgent(ctx, machine, kind, name, cwd, label, args)
		var he *HerdrError
		if err == nil || (errors.As(err, &he) && (he.Code == "agent_not_ready" || he.Code == "agent_blocked")) {
			if kind != "codex" {
				return pane, nil
			}
			err = sp.waitCodexSession(ctx, pane)
			if err == nil {
				return pane, nil
			}
		}
		if ws != "" {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			closeErr := sp.s.herdr.Call(closeCtx, "workspace.close", map[string]any{"workspace_id": ws}, nil)
			cancel()
			if closeErr != nil {
				return "", fmt.Errorf("%w（关闭启动窗格失败：%v）", err, closeErr)
			}
		}
		if attempt != 0 || kind != "codex" || !routingTimeout(err.Error()) {
			return "", fmt.Errorf("%s @ %s: %w", kind, firstNonEmpty(machine, "Hub"), err)
		}
		sp.mu.Lock()
		sp.addEntryLocked("event", mainThread, fmt.Sprintf("%s @ %s 正在等待网络恢复，10 秒后重试启动（%v）", name, firstNonEmpty(machine, "Hub"), err), "", "info")
		sp.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", err
		case <-time.After(10 * time.Second):
		}
	}
}
