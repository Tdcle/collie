package collie

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"sync"
)

func cliShow(args []string) error { return runShow(args, os.Stdout) }

func runShow(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	var n int
	for _, key := range []string{"context", "C"} {
		fs.IntVar(&n, key, -1, "chat messages on each side of eID or tID (1..10)")
	}
	full := fs.Bool("full", false, "include full worker task")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"context": true, "C": true},
		map[string]bool{"full": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	context := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "full" {
			context = true
		}
	})
	if fs.NArg() == 0 || context && (n < 1 || n > 10 || *full) {
		return errors.New("usage: collie show [--full | -C 1..10] ID...")
	}
	suffix := "?fold=1"
	if context {
		suffix = fmt.Sprintf("?context=%d", n)
	} else if *full {
		suffix = ""
	}
	// Bound both concurrency and buffered results. Emit in command-line order.
	failed := 0
	for start := 0; start < fs.NArg(); start += 4 {
		ids := fs.Args()[start:min(start+4, fs.NArg())]
		results := make([][]byte, len(ids))
		errs := make([]error, len(ids))
		var wg sync.WaitGroup
		for i, id := range ids {
			wg.Go(func() { results[i], errs[i] = cliCall("GET", "/api/super/show/"+url.PathEscape(id)+suffix, nil) })
		}
		wg.Wait()
		for i, id := range ids {
			if fs.NArg() > 1 {
				fmt.Fprintf(out, "--- %s ---\n", id)
			}
			if errs[i] != nil {
				if fs.NArg() == 1 {
					return errs[i]
				}
				fmt.Fprintln(out, errs[i])
				failed++
			} else if _, err := out.Write(results[i]); err != nil {
				return err
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("show failed for %d of %d targets", failed, fs.NArg())
	}
	return nil
}
