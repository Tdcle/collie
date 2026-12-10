package collie

import (
	"flag"
	"fmt"
	"net/url"
)

func cliProjectMemory(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: collie project-memory propose|proposals|approve|reject|commit|revert|show [flags]")
	}
	action := args[0]
	fs := flag.NewFlagSet("project-memory "+action, flag.ContinueOnError)
	var c memoryCommand
	var evidence flagList
	var archive bool
	var status string
	switch action {
	case "propose", "commit":
		fs.StringVar(&c.Layer, "layer", "current", "current, conventions, decisions, tasks, archive")
		fs.StringVar(&c.Slug, "slug", "current", "document slug")
		fs.Int64Var(&c.Base, "base-rev", 0, "expected current revision (0 for a new document)")
		if action == "propose" {
			fs.Var(&evidence, "evidence", "evidence pointer (repeatable)")
		}
		fs.StringVar(&c.Task, "task-id", "", "source task")
	case "approve", "reject":
		fs.StringVar(&c.Proposal, "proposal-id", "", "proposal under review")
	case "revert":
		fs.StringVar(&c.Revision, "rev-id", "", "revision to undo")
	case "show":
		fs.BoolVar(&archive, "archive", false, "include archived documents")
	case "proposals":
		fs.StringVar(&status, "status", "", "pending, approved or rejected (default: all)")
	default:
		return fmt.Errorf("unknown project-memory action %q", action)
	}
	switch action {
	case "propose", "commit", "show", "proposals":
		fs.StringVar(&c.Project, "project-id", "", "registered project ID")
	}
	switch action {
	case "propose", "commit", "show":
		fs.StringVar(&c.Attempt, "attempt-id", "", "source worker attempt")
	}
	switch action {
	case "approve", "reject", "commit", "revert":
		fs.StringVar(&c.Reason, "reason", "", "review rationale and evidence checked")
	}
	switch action {
	case "approve", "commit", "revert":
		fs.BoolVar(&c.Force, "force", false, "allow a non-append change to decisions")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if action == "propose" || action == "commit" {
		content, err := textArg(fs)
		if err != nil {
			return err
		}
		c.Content = content
		c.Evidence = evidence
	} else if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	path := "/api/super/project-memory/" + action
	if action == "show" || action == "proposals" {
		q := url.Values{"project_id": {c.Project}}
		if archive {
			q.Set("archive", "1")
		}
		if status != "" {
			q.Set("status", status)
		}
		if c.Attempt != "" {
			q.Set("attempt_id", c.Attempt)
		}
		return cliDiagnostics(path, q)
	}
	out, err := cliCall("POST", path, c)
	if err == nil {
		printResult(out)
	}
	return err
}
