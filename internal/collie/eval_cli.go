package collie

import (
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"
)

const defaultEventLimit = 50
const maxEventLimit = 500

func ledgerLimit(n int) error {
	if n < 1 || n > maxEventLimit {
		return fmt.Errorf("limit must be between 1 and %d", maxEventLimit)
	}
	return nil
}

func (s *Server) ledgerEvents(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	n := defaultEventLimit
	if q.Has("limit") {
		var err error
		n, err = strconv.Atoi(q.Get("limit"))
		if err != nil || ledgerLimit(n) != nil {
			writeJSON(w, 400, map[string]string{"error": fmt.Sprintf("limit must be between 1 and %d", maxEventLimit)})
			return
		}
	}
	events, err := s.sup.ledger.recentEvents(r.Context(), q.Get("task"), n)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"events": events})
}

func cliEval(args []string) error {
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	window := fs.String("window", "24h", "24h, 7d or all")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: collie eval [--window 24h|7d|all]")
	}
	if _, err := evalSince(*window, time.Now()); err != nil {
		return err
	}
	return cliDiagnostics("/api/super/eval", url.Values{"window": {*window}})
}

func cliLedger(args []string) error {
	const usage = "usage: collie ledger pending [--project-id ID] | storage [--apply PREVIEW_DIGEST] | events [--task TASK_ID] [--limit N] | accept --attempt-id ATTEMPT [--revision N] [--authorize-review] [--note TEXT] [--passed ID=evidence] TASK | rework --attempt-id ATTEMPT [--passed ID] --failed ID=evidence TASK"
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	switch args[0] {
	case "-h", "--help":
		fmt.Println(usage)
		return nil
	case "accept", "rework":
		return cliReview("ledger "+args[0], args[1:])
	case "pending":
		fs := flag.NewFlagSet("ledger pending", flag.ContinueOnError)
		project := fs.String("project-id", "", "filter by project")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if fs.NArg() != 0 {
			return fmt.Errorf("%s", usage)
		}
		return cliDiagnostics("/api/super/ledger/pending", url.Values{"project_id": {*project}})
	case "storage":
		const path = "/api/super/ledger/storage"
		if len(args) == 1 {
			return cliDiagnostics(path, nil)
		}
		if len(args) != 3 || args[1] != "--apply" || len(args[2]) != 64 {
			return fmt.Errorf("%s", usage)
		}
		b, err := cliCall("POST", path, map[string]string{"digest": args[2]})
		if err == nil {
			printResult(b)
		}
		return err
	case "events":
	default:
		return fmt.Errorf("%s", usage)
	}
	fs := flag.NewFlagSet("ledger events", flag.ContinueOnError)
	task := fs.String("task", "", "filter by task ID")
	limit := fs.Int("limit", defaultEventLimit, "maximum events, newest first")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if err := ledgerLimit(*limit); err != nil {
		return err
	}
	q := url.Values{"limit": {strconv.Itoa(*limit)}}
	if *task != "" {
		q.Set("task", *task)
	}
	return cliDiagnostics("/api/super/ledger/events", q)
}

func cliDiagnostics(path string, q url.Values) error {
	b, err := cliCall(http.MethodGet, path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(b)
	return err
}
