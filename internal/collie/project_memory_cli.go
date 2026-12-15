package collie

import (
	"flag"
	"fmt"
	"net/url"
	"os"
	"strconv"
)

func cliProjectMemory(args []string) error {
	const usage = "usage: collie project-memory write|propose|proposals|approve|reject|commit|revert|restore|show|search [flags]"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	action := args[0]
	if action == "-h" || action == "--help" {
		fmt.Println(usage)
		return nil
	}
	fs := flag.NewFlagSet("project-memory "+action, flag.ContinueOnError)
	var c memoryCommand
	var evidence flagList
	var archive bool
	var status, query string
	var limit int
	var baseRev int64
	var autoBase bool
	switch action {
	case "write", "propose", "commit":
		fs.StringVar(&c.Layer, "layer", "current", "current, conventions, decisions, tasks, archive")
		fs.StringVar(&c.Slug, "slug", "current", "document slug")
		fs.StringVar(&c.Content, "content", "", "full document content (mutually exclusive with --section)")
		defaultBase := int64(0)
		if action == "write" {
			defaultBase = -1
			fs.BoolVar(&autoBase, "auto-base", false, "automatically resolve current base_rev")
		}
		fs.Int64Var(&baseRev, "base-rev", defaultBase, "expected current revision (0 for a new document; write auto-resolves if omitted)")
		if action == "propose" {
			fs.Var(&evidence, "evidence", "evidence pointer (repeatable)")
		}
		if action == "propose" || action == "write" {
			fs.StringVar(&c.Worker, "worker", os.Getenv("COLLIE_WORKER"), "source worker name")
			fs.StringVar(&c.Section, "section", "", "target H2 section title for atomic section edit")
			fs.StringVar(&c.Append, "append", "", "line(s) to append into --section (deduplicated)")
			fs.StringVar(&c.Remove, "remove", "", "line(s) to remove from --section")
		}
		fs.StringVar(&c.Task, "task-id", "", "source task")
	case "approve", "reject":
		fs.StringVar(&c.Proposal, "proposal-id", "", "proposal under review")
		if action == "approve" {
			fs.BoolVar(&c.All, "all", false, "batch approve all pending proposals (skipping base_rev conflicts)")
		}
	case "revert", "restore":
		fs.StringVar(&c.Revision, "rev-id", "", "revision to undo, or Dream archive revision to restore")
	case "search":
		fs.StringVar(&query, "query", "", "search committed passages")
		fs.IntVar(&limit, "limit", 10, "maximum matching passages")
		fs.BoolVar(&archive, "include-archive", false, "search archived passages")
	case "show":
		fs.BoolVar(&archive, "archive", false, "include archived documents")
	case "proposals":
		fs.StringVar(&status, "status", "", "pending, approved or rejected (default: all)")
	default:
		return fmt.Errorf("unknown project-memory action %q", action)
	}
	switch action {
	case "write", "propose", "commit", "search", "show", "proposals", "approve", "reject", "revert", "restore":
		fs.StringVar(&c.Project, "project-id", "", "registered project ID")
	}
	switch action {
	case "write", "propose", "commit", "search", "show":
		fs.StringVar(&c.Attempt, "attempt-id", "", "source worker attempt")
	}
	switch action {
	case "write", "approve", "reject", "commit", "revert", "restore":
		fs.StringVar(&c.Reason, "reason", "", "review rationale and evidence checked")
	}
	switch action {
	case "write", "approve", "commit", "revert":
		fs.BoolVar(&c.Force, "force", false, "allow a non-append change to decisions")
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if action == "write" {
		if autoBase && baseRev >= 0 {
			return fmt.Errorf("cannot combine --base-rev with --auto-base")
		}
		if autoBase || baseRev < 0 {
			c.AutoBase = true
			c.Base = 0
		} else {
			c.Base = baseRev
		}
	} else if action == "propose" || action == "commit" {
		c.Base = baseRev
	}
	if action == "restore" && (c.Project == "" || c.Revision == "") {
		return fmt.Errorf("restore requires --project-id and archive --rev-id")
	}
	if action == "approve" && c.All && c.Proposal != "" {
		return fmt.Errorf("cannot combine --all with --proposal-id")
	}
	if (c.Project != "" || c.All) && (action == "approve" || action == "reject" || action == "revert" || action == "restore") {
		if err := requireReviewCap(); err != nil {
			return err
		}
	}
	if action == "propose" || action == "write" {
		c.Attempt = firstNonEmpty(c.Attempt, os.Getenv("COLLIE_ATTEMPT_ID"))
		c.Task = firstNonEmpty(c.Task, os.Getenv("COLLIE_TASK_ID"))
	}
	if action == "write" || action == "propose" || action == "commit" {
		isSection := c.Section != "" || c.Append != "" || c.Remove != ""
		if isSection {
			if c.Content != "" || fs.NArg() > 0 {
				return fmt.Errorf("cannot combine --section with full content")
			}
		} else if c.Content != "" {
			if fs.NArg() > 0 {
				return fmt.Errorf("cannot combine --content with positional content")
			}
		} else {
			content, err := textArg(fs)
			if err != nil {
				return err
			}
			c.Content = content
		}
		c.Evidence = evidence
	} else if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	path := "/api/super/project-memory/" + action
	if action == "show" || action == "search" || action == "proposals" {
		q := url.Values{"project_id": {c.Project}}
		if action == "search" {
			q.Set("query", query)
			q.Set("limit", strconv.Itoa(limit))
			q.Set("include_archive", strconv.FormatBool(archive))
		} else if archive {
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
