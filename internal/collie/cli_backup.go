package collie

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const backupUsageText = `usage: collie backup [--out PATH | -o PATH] [--dir DIR | --data-dir DIR] [--include-secrets] [--json]

Create a consistent, manifest + SHA-256 verified backup archive (.zip, mode 0600)
of a Collie Hub data directory. Safe to run while the Hub is running (uses
SQLite VACUUM INTO online snapshot; never copies raw WAL files).

Includes:
  - herd.db (online consistent SQLite snapshot)
  - router/memory/, router/dreams/, and router/skills/
  - credentials (secrets.json, token, secrets/) ONLY when --include-secrets is passed

Flags:
  -o, --out PATH         output .zip path or directory (default: ./collie-backup-YYYYMMDD-HHMMSS.zip)
  --dir, --data-dir DIR  Collie Hub data directory (default: COLLIE_HOME or ~/.collie)
  --include-secrets      include secrets.json, token, and secrets/ in the 0600 archive
  --json                 output machine-readable JSON
`

const restoreUsageText = `usage: collie restore <archive> [--dir DIR | --data-dir DIR] [--dry-run | --verify-only] [--force] [--json]

Verify and atomically restore a Collie Hub backup archive created by ` + "`collie backup`" + `.
Refuses to overwrite while a Hub holds hub.lock against the target directory (even with --force).

Flags:
  --dir, --data-dir DIR     target Collie Hub data directory (default: COLLIE_HOME or ~/.collie)
  --dry-run, --verify-only  verify manifest, SHA-256, and SQLite integrity without writing files
  --force                   auto-backup existing target state and overwrite (never bypasses hub.lock)
  --json                    output machine-readable JSON
`

func cliBackup(args []string) error {
	return runBackupCLI(args, os.Stdout, os.Stderr)
}

func cliRestore(args []string) error {
	return runRestoreCLI(args, os.Stdout, os.Stderr)
}

func isCLIHelpToken(s string) bool {
	switch strings.TrimSpace(s) {
	case "-h", "--help", "help":
		return true
	default:
		return false
	}
}

func writeCLIJSONLine(out io.Writer, raw []byte) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		_, err := io.WriteString(out, "{}\n")
		return err
	}
	_, err := io.WriteString(out, trimmed+"\n")
	return err
}

func runBackupCLI(args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) > 0 && isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, backupUsageText)
		return err
	}
	fs := flag.NewFlagSet("backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stdout, backupUsageText) }
	outPath := fs.String("out", "", "output .zip path or directory")
	outShort := fs.String("o", "", "shorthand for --out")
	dir := fs.String("dir", "", "Collie Hub data directory (default: COLLIE_HOME or ~/.collie)")
	dataDir := fs.String("data-dir", "", "alias for --dir")
	includeSecrets := fs.Bool("include-secrets", false, "include secrets.json, token, and secrets/ in the 0600 archive")
	asJSON := fs.Bool("json", false, "output machine-readable JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"out": true, "o": true, "dir": true, "data-dir": true},
		map[string]bool{"include-secrets": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["out"] && seen["o"] {
		return errors.New("specify output path via --out OR -o, not both")
	}
	if seen["dir"] && seen["data-dir"] {
		return errors.New("specify data directory via --dir OR --data-dir, not both")
	}
	finalOut := strings.TrimSpace(*outPath)
	if seen["o"] {
		finalOut = strings.TrimSpace(*outShort)
	}
	finalDir := strings.TrimSpace(*dir)
	if seen["data-dir"] {
		finalDir = strings.TrimSpace(*dataDir)
	}

	pos := fs.Args()
	if len(pos) > 1 {
		return fmt.Errorf("unexpected arguments: %s (try: collie backup --help)", strings.Join(pos, " "))
	}
	if len(pos) == 1 {
		if seen["out"] || seen["o"] {
			return errors.New("specify output path via --out/-o OR positional argument, not both")
		}
		finalOut = strings.TrimSpace(pos[0])
	}

	res, err := CreateHubBackup(context.Background(), BackupOptions{
		Dir:            finalDir,
		OutPath:        finalOut,
		IncludeSecrets: *includeSecrets,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		raw, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return writeCLIJSONLine(stdout, raw)
	}
	return writeBackupCLIOutput(stdout, res)
}

func writeBackupCLIOutput(out io.Writer, res *BackupResult) error {
	fmt.Fprintf(out, "Backup created: %s (%s, mode 0600)\n", res.ArchivePath, formatBackupBytes(res.ArchiveBytes))
	fmt.Fprintf(out, "  Source:  %s\n", res.SourceDir)
	fmt.Fprintf(out, "  Content: %d files (herd.db %s, entries=%d, workers=%d, threads=%d)\n",
		res.FileCount, formatBackupBytes(res.DBBytes), res.EntryCount, res.WorkerCount, res.ThreadCount)
	if res.IncludeSecrets {
		fmt.Fprintln(out, "  Secrets: INCLUDED (secrets.json / token / secrets/) — store and transfer securely")
	} else if len(res.ExcludedSecrets) > 0 {
		fmt.Fprintf(out, "  Secrets: excluded (%s)\n", strings.Join(res.ExcludedSecrets, ", "))
	} else {
		fmt.Fprintln(out, "  Secrets: none present (excluded by default)")
	}
	return nil
}

func runRestoreCLI(args []string, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	if len(args) > 0 && isCLIHelpToken(args[0]) {
		_, err := fmt.Fprint(stdout, restoreUsageText)
		return err
	}
	if len(args) == 0 {
		return errors.New("backup archive path is required (usage: collie restore <archive> [--dir DIR] [--dry-run | --verify-only] [--force] [--json])")
	}
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stdout, restoreUsageText) }
	dir := fs.String("dir", "", "target Collie Hub data directory (default: COLLIE_HOME or ~/.collie)")
	dataDir := fs.String("data-dir", "", "alias for --dir")
	dryRun := fs.Bool("dry-run", false, "verify manifest, SHA-256, and SQLite integrity without writing")
	verifyOnly := fs.Bool("verify-only", false, "alias for --dry-run")
	force := fs.Bool("force", false, "auto-backup existing target state and overwrite")
	asJSON := fs.Bool("json", false, "output machine-readable JSON")
	reordered := reorderKnownFlagsFirst(
		args,
		map[string]bool{"dir": true, "data-dir": true},
		map[string]bool{"dry-run": true, "verify-only": true, "force": true, "json": true, "h": true, "help": true},
	)
	if err := fs.Parse(reordered); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	seen := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["dir"] && seen["data-dir"] {
		return errors.New("specify target directory via --dir OR --data-dir, not both")
	}
	finalDir := strings.TrimSpace(*dir)
	if seen["data-dir"] {
		finalDir = strings.TrimSpace(*dataDir)
	}
	if fs.NArg() != 1 {
		return errors.New("backup archive path is required (usage: collie restore <archive> [--dir DIR] [--dry-run | --verify-only] [--force] [--json])")
	}

	res, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         finalDir,
		ArchivePath: strings.TrimSpace(fs.Arg(0)),
		DryRun:      *dryRun || *verifyOnly,
		Force:       *force,
	})
	if err != nil {
		return err
	}
	if *asJSON {
		raw, err := json.Marshal(res)
		if err != nil {
			return err
		}
		return writeCLIJSONLine(stdout, raw)
	}
	return writeRestoreCLIOutput(stdout, res)
}

func writeRestoreCLIOutput(out io.Writer, res *RestoreResult) error {
	if res.DryRun {
		fmt.Fprintf(out, "Dry-run verified: %s (%d files SHA-256 OK, SQLite integrity_check OK)\n", res.ArchivePath, res.VerifiedFiles)
	} else {
		fmt.Fprintf(out, "Restore completed: %s -> %s (%d files verified & restored)\n", res.ArchivePath, res.TargetDir, res.VerifiedFiles)
	}
	fmt.Fprintf(out, "  Created:   %s (collie %s)\n", res.ManifestCreatedAt.Format("2006-01-02 15:04:05 UTC"), orStr(res.ManifestCollieVer, "unknown"))
	fmt.Fprintf(out, "  Target:    %s\n", res.TargetDir)
	if res.DryRun {
		if res.HubRunning {
			fmt.Fprintf(out, "  Hub state: RUNNING (%s) — stop Hub before restoring\n", res.HubHolder)
		} else {
			fmt.Fprintln(out, "  Hub state: stopped (safe to restore)")
		}
		if res.TargetHasData {
			fmt.Fprintf(out, "  Existing:  %s (requires --force; will auto-backup first)\n", strings.Join(res.ExistingItems, ", "))
		} else {
			fmt.Fprintln(out, "  Existing:  none (clean directory)")
		}
	} else if res.PreRestoreBackup != "" {
		fmt.Fprintf(out, "  Backup:    %s\n", res.PreRestoreBackup)
	}

	switch {
	case len(res.SecretsRestored) > 0:
		fmt.Fprintf(out, "  Secrets:   %s (mode 0600)\n", strings.Join(res.SecretsRestored, ", "))
	case len(res.SecretsPreserved) > 0:
		fmt.Fprintf(out, "  Secrets:   archive excluded secrets; kept existing local %s\n", strings.Join(res.SecretsPreserved, ", "))
	case len(res.ExcludedSecrets) > 0:
		fmt.Fprintf(out, "  Secrets:   excluded from archive (%s)\n", strings.Join(res.ExcludedSecrets, ", "))
	}

	if res.DryRun {
		fmt.Fprintf(out, "  Files (%d):\n", len(res.RestoredFiles))
		for _, f := range res.RestoredFiles {
			fmt.Fprintf(out, "    - %s\n", f)
		}
	}
	return nil
}

func formatBackupBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
