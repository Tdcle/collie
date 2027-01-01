package collie

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func seedBackupTestHubDir(t *testing.T, dir string, tag string) {
	t.Helper()
	for _, sub := range []string{
		"router/memory/notes",
		"router/memory/tasks/done",
		"router/dreams",
		"router/skills/demo-skill",
		"agents",
		"providers",
		"plugins/demo-plug",
	} {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(sub)), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	db, err := openDB(filepath.Join(dir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO kv(k,v) VALUES('tag',?)`, tag); err != nil {
		db.Close()
		t.Fatalf("seed kv: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES('e1',1,1735550000,'chat:main',?)`,
		fmt.Sprintf(`{"id":"e1","role":"user","thread":"chat:main","text":"hello %s"}`, tag)); err != nil {
		db.Close()
		t.Fatalf("seed entries: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	mustWrite := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	mustWrite("router/memory/instructions.md", "# Rules\n"+tag+"\n")
	mustWrite("router/memory/notes/index.md", "- ops.md\n")
	mustWrite("router/memory/notes/ops.md", "# Ops\n"+tag+"\n")
	mustWrite("router/memory/tasks/.keep", "")
	mustWrite("router/memory/tasks/done/.keep", "")
	mustWrite("router/dreams/2026-12-30.md", "# Dream\n"+tag+"\n")
	mustWrite("router/dreams/2026-12-30.skills.json", `{"proposals":[]}`+"\n")
	mustWrite("router/skills/demo-skill/SKILL.md", "---\nname: demo-skill\ndescription: demo\n---\n"+tag+"\n")
	mustWrite("router/skills/demo-skill/extra.txt", "extra-"+tag+"\n")
	// Files from upstream / non-backup scope that MUST be excluded.
	mustWrite("hubs.json", `[{"key":"h1","name":"Remote","url":"http://198.51.100.1:7788","token":"must-not-pack"}]`)
	mustWrite("custom.css", "body { color: red; }\n")
	mustWrite("agents/custom.json", `{"id":"custom"}`)
	mustWrite("providers/demo.json", `{"kind":"demo"}`)
	mustWrite("plugins/demo-plug/config.json", `{"enabled":true}`)
}

func assertMode0600(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s perm = %o, want 0600", path, fi.Mode().Perm())
	}
}

func TestBackupOnlineWALConcurrentConsistency(t *testing.T) {
	srcDir := t.TempDir()
	seedBackupTestHubDir(t, srcDir, "wal-live")

	// Add hidden, temp, marker, and symlink entries that MUST be skipped.
	_ = os.WriteFile(filepath.Join(srcDir, "router", "memory", ".hidden.md"), []byte("ignore"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "router", "memory", "scratch.tmp"), []byte("ignore"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "router", "skills", "demo-skill", ".collie-mirror"), []byte("marker"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "router", "skills", "demo-skill", ".collie-managed"), []byte("marker"), 0o600)
	_ = os.Symlink(filepath.Join(srcDir, "router", "memory", "instructions.md"), filepath.Join(srcDir, "router", "memory", "link.md"))

	// Keep an active WAL writer open with autocheckpoint disabled so committed
	// transactions remain in herd.db-wal during online backup.
	db, err := openDB(filepath.Join(srcDir, "herd.db"))
	if err != nil {
		t.Fatalf("openDB: %v", err)
	}
	defer db.Close()

	if _, err := db.Exec(`PRAGMA wal_autocheckpoint=0`); err != nil {
		t.Fatalf("disable autocheckpoint: %v", err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO kv(k,v) VALUES('txn_count','0')`); err != nil {
		t.Fatalf("init txn_count: %v", err)
	}

	stopCh := make(chan struct{})
	var writerWG sync.WaitGroup
	var writtenTxns atomic.Int64
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		seq := int64(1)
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			tx, err := db.Begin()
			if err != nil {
				continue
			}
			seq++
			id := fmt.Sprintf("e%d", seq)
			data := fmt.Sprintf(`{"id":%q,"role":"user","thread":"chat:main","text":"wal-txn-%d"}`, id, seq)
			if _, err := tx.Exec(`INSERT INTO entries(id,n,at,thread,data) VALUES(?,?,?,?,?)`, id, seq, 1735550000+seq, "chat:main", data); err != nil {
				_ = tx.Rollback()
				continue
			}
			nextCount := writtenTxns.Load() + 1
			if _, err := tx.Exec(`INSERT INTO kv(k,v) VALUES('txn_count',?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, strconv.FormatInt(nextCount, 10)); err != nil {
				_ = tx.Rollback()
				continue
			}
			if err := tx.Commit(); err == nil {
				writtenTxns.Store(nextCount)
			}
			if nextCount%25 == 0 {
				time.Sleep(time.Millisecond)
			}
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for writtenTxns.Load() < 30 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if writtenTxns.Load() < 10 {
		close(stopCh)
		writerWG.Wait()
		t.Fatalf("expected active WAL writes before backup, got %d", writtenTxns.Load())
	}
	if fi, err := os.Stat(filepath.Join(srcDir, "herd.db-wal")); err != nil || fi.Size() == 0 {
		close(stopCh)
		writerWG.Wait()
		t.Fatalf("expected non-empty herd.db-wal during live writes (err=%v)", err)
	}

	outDir := t.TempDir()
	var archives []string
	for i := 0; i < 3; i++ {
		outPath := filepath.Join(outDir, fmt.Sprintf("snap-%d.zip", i))
		res, err := CreateHubBackup(context.Background(), BackupOptions{
			Dir:     srcDir,
			OutPath: outPath,
		})
		if err != nil {
			close(stopCh)
			writerWG.Wait()
			t.Fatalf("CreateHubBackup #%d failed under active WAL writes: %v", i, err)
		}
		assertMode0600(t, res.ArchivePath)
		archives = append(archives, res.ArchivePath)
		time.Sleep(15 * time.Millisecond)
	}

	close(stopCh)
	writerWG.Wait()

	for i, arc := range archives {
		manifest, err := inspectAndVerifyBackupArchive(arc)
		if err != nil {
			t.Fatalf("verify archive #%d: %v", i, err)
		}
		paths := make(map[string]bool, len(manifest.Files))
		for _, f := range manifest.Files {
			paths[f.Path] = true
		}
		for _, want := range []string{
			"herd.db",
			"router/memory/instructions.md",
			"router/memory/notes/index.md",
			"router/memory/notes/ops.md",
			"router/memory/tasks/.keep",
			"router/memory/tasks/done/.keep",
			"router/dreams/2026-12-30.md",
			"router/dreams/2026-12-30.skills.json",
			"router/skills/demo-skill/SKILL.md",
			"router/skills/demo-skill/extra.txt",
		} {
			if !paths[want] {
				t.Fatalf("archive #%d missing expected file %q", i, want)
			}
		}
		for _, forbid := range []string{
			"herd.db-wal",
			"herd.db-shm",
			"router/memory/.hidden.md",
			"router/memory/scratch.tmp",
			"router/memory/link.md",
			"router/skills/demo-skill/.collie-mirror",
			"router/skills/demo-skill/.collie-managed",
			"hubs.json",
			"custom.css",
			"agents/custom.json",
			"providers/demo.json",
			"plugins/demo-plug/config.json",
		} {
			if paths[forbid] {
				t.Fatalf("archive #%d unexpectedly packed %q", i, forbid)
			}
		}

		dstDir := filepath.Join(t.TempDir(), fmt.Sprintf("restored-%d", i))
		if _, err := RestoreHubBackup(context.Background(), RestoreOptions{
			Dir:         dstDir,
			ArchivePath: arc,
		}); err != nil {
			t.Fatalf("restore archive #%d: %v", i, err)
		}
		if err := verifySQLiteIntegrity(filepath.Join(dstDir, "herd.db")); err != nil {
			t.Fatalf("restored #%d integrity_check failed: %v", i, err)
		}
		rdb, err := openReadOnlyDB(filepath.Join(dstDir, "herd.db"), nil)
		if err != nil {
			t.Fatalf("open restored db #%d: %v", i, err)
		}
		var entryCnt int
		var txnCntRaw string
		err1 := rdb.QueryRow(`SELECT COUNT(*) FROM entries`).Scan(&entryCnt)
		err2 := rdb.QueryRow(`SELECT v FROM kv WHERE k = 'txn_count'`).Scan(&txnCntRaw)
		rdb.Close()
		if err1 != nil || err2 != nil {
			t.Fatalf("query restored db #%d failed: err1=%v err2=%v", i, err1, err2)
		}
		txnCnt, err := strconv.Atoi(txnCntRaw)
		if err != nil {
			t.Fatalf("parse txn_count %q: %v", txnCntRaw, err)
		}
		if txnCnt < 10 {
			t.Fatalf("archive #%d missing uncheckpointed WAL txns: txnCnt=%d", i, txnCnt)
		}
		if entryCnt != 1+txnCnt {
			t.Fatalf("archive #%d torn transaction detected: entries=%d want 1+%d", i, entryCnt, txnCnt)
		}
		for _, rel := range []string{
			"router/memory/instructions.md",
			"router/dreams/2026-12-30.md",
			"router/skills/demo-skill/SKILL.md",
			"router/skills/demo-skill/extra.txt",
		} {
			wantBytes, _ := os.ReadFile(filepath.Join(srcDir, filepath.FromSlash(rel)))
			gotBytes, err := os.ReadFile(filepath.Join(dstDir, filepath.FromSlash(rel)))
			if err != nil || !bytes.Equal(wantBytes, gotBytes) {
				t.Fatalf("restored #%d %s mismatch: err=%v", i, rel, err)
			}
		}
	}
}

func TestBackupSecretProtectionAndIncludeSecrets(t *testing.T) {
	srcDir := t.TempDir()
	seedBackupTestHubDir(t, srcDir, "secrets-test")

	const (
		fakeMasterTok  = "master_synthetic_secret_token_88888888"
		fakeSecretsVal = "secrets_json_synthetic_value_99999999"
		fakePAT        = "ghp_synthetic_pat_token_77777777"
		fakeTempPAT    = "ghp_transient_temp_pat_66666666"
		fakeNodeTok    = "node_synthetic_token_55555555"
	)

	if err := os.MkdirAll(filepath.Join(srcDir, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "token"), []byte(fakeMasterTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "secrets.json"), []byte(`{"k":"`+fakeSecretsVal+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "secrets", "github.pat"), []byte(fakePAT+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "secrets", ".pat-temp"), []byte(fakeTempPAT+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "node.json"), []byte(`{"hub":"http://198.51.100.10:7788","token":"`+fakeNodeTok+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Default backup MUST exclude token, secrets.json, and secrets/.
	safeZip := filepath.Join(t.TempDir(), "safe.zip")
	safeRes, err := CreateHubBackup(context.Background(), BackupOptions{
		Dir:     srcDir,
		OutPath: safeZip,
	})
	if err != nil {
		t.Fatalf("CreateHubBackup(safe): %v", err)
	}
	if safeRes.IncludeSecrets {
		t.Fatal("expected IncludeSecrets == false by default")
	}
	for _, wantExcl := range []string{"secrets.json", "secrets/github.pat", "token"} {
		if !slices.Contains(safeRes.ExcludedSecrets, wantExcl) {
			t.Fatalf("expected %q in ExcludedSecrets, got %v", wantExcl, safeRes.ExcludedSecrets)
		}
	}

	zr, err := zip.OpenReader(safeZip)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if f.Name == "secrets.json" || f.Name == "token" || f.Name == "node.json" || strings.HasPrefix(f.Name, "secrets/") {
			zr.Close()
			t.Fatalf("safe backup leaked forbidden file %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			zr.Close()
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(rc)
		rc.Close()
		for _, sec := range []string{fakeMasterTok, fakeSecretsVal, fakePAT, fakeTempPAT, fakeNodeTok} {
			if bytes.Contains(raw, []byte(sec)) {
				zr.Close()
				t.Fatalf("safe backup leaked secret %q inside %q", sec, f.Name)
			}
		}
	}
	zr.Close()

	// Restoring a no-secrets archive onto a directory with existing secrets preserves them untouched.
	dstPreserve := t.TempDir()
	localTok := "local_existing_master_token_keepme"
	localSec := `{"local":"keep"}`
	localPAT := "ghp_local_keep_pat_123456"
	if err := os.MkdirAll(filepath.Join(dstPreserve, "secrets"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dstPreserve, "token"), []byte(localTok+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(dstPreserve, "secrets.json"), []byte(localSec), 0o600)
	_ = os.WriteFile(filepath.Join(dstPreserve, "secrets", "github.pat"), []byte(localPAT), 0o600)

	presRes, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         dstPreserve,
		ArchivePath: safeZip,
		Force:       true,
	})
	if err != nil {
		t.Fatalf("restore(preserve secrets): %v", err)
	}
	for _, want := range []string{"secrets.json", "secrets/github.pat", "token"} {
		if !slices.Contains(presRes.SecretsPreserved, want) {
			t.Fatalf("expected %q in SecretsPreserved, got %v", want, presRes.SecretsPreserved)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dstPreserve, "token")); strings.TrimSpace(string(got)) != localTok {
		t.Fatalf("local token not preserved: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(dstPreserve, "secrets.json")); string(got) != localSec {
		t.Fatalf("local secrets.json not preserved: %q", string(got))
	}
	if got, _ := os.ReadFile(filepath.Join(dstPreserve, "secrets", "github.pat")); string(got) != localPAT {
		t.Fatalf("local secrets/github.pat not preserved: %q", string(got))
	}

	// 2. Explicit --include-secrets packs token, secrets.json, and secrets/github.pat (never node.json or .pat-temp).
	fullZip := filepath.Join(t.TempDir(), "full.zip")
	fullRes, err := CreateHubBackup(context.Background(), BackupOptions{
		Dir:            srcDir,
		OutPath:        fullZip,
		IncludeSecrets: true,
	})
	if err != nil {
		t.Fatalf("CreateHubBackup(full): %v", err)
	}
	if !fullRes.IncludeSecrets || len(fullRes.ExcludedSecrets) != 0 {
		t.Fatalf("unexpected full backup secret status: %+v", fullRes)
	}
	dstFull := filepath.Join(t.TempDir(), "restored-full")
	restFull, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         dstFull,
		ArchivePath: fullZip,
	})
	if err != nil {
		t.Fatalf("restore(full): %v", err)
	}
	if !slices.Equal(restFull.SecretsRestored, []string{"secrets.json", "secrets/github.pat", "token"}) {
		t.Fatalf("unexpected SecretsRestored: %v", restFull.SecretsRestored)
	}
	for _, sf := range []string{"secrets.json", "secrets/github.pat", "token"} {
		assertMode0600(t, filepath.Join(dstFull, filepath.FromSlash(sf)))
	}
	if gotPAT, err := readPAT(filepath.Join(dstFull, "secrets")); err != nil || gotPAT != fakePAT {
		t.Fatalf("readPAT mismatch: got=%q err=%v", gotPAT, err)
	}
	if _, err := os.Stat(filepath.Join(dstFull, "node.json")); !os.IsNotExist(err) {
		t.Fatal("node.json must never be restored")
	}
	if _, err := os.Stat(filepath.Join(dstFull, "secrets", ".pat-temp")); !os.IsNotExist(err) {
		t.Fatal("transient secrets/.pat-temp must never be packed or restored")
	}
}

func rewriteBackupTestZip(t *testing.T, srcZip, dstZip string, mutate func(entries map[string][]byte, extraHeaders *[]zip.FileHeader)) {
	t.Helper()
	zr, err := zip.OpenReader(srcZip)
	if err != nil {
		t.Fatalf("open src zip: %v", err)
	}
	entries := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			zr.Close()
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		rc.Close()
		entries[f.Name] = b
	}
	zr.Close()

	var extraHeaders []zip.FileHeader
	mutate(entries, &extraHeaders)

	out, err := os.Create(dstZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	names := make([]string, 0, len(entries))
	for k := range entries {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(entries[name]); err != nil {
			t.Fatal(err)
		}
	}
	for _, hdr := range extraHeaders {
		h := hdr
		w, err := zw.CreateHeader(&h)
		if err != nil {
			t.Fatal(err)
		}
		if h.Mode()&os.ModeSymlink != 0 || ((h.ExternalAttrs>>16)&0o170000) == 0o120000 {
			_, _ = w.Write([]byte("/etc/passwd"))
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func addManifestEntry(entries map[string][]byte, rel string, content []byte, secret bool) {
	sum := sha256.Sum256(content)
	entries[rel] = content
	var m BackupManifest
	_ = json.Unmarshal(entries[backupManifestFilename], &m)
	m.Files = append(m.Files, BackupManifestFile{
		Path:   rel,
		Size:   int64(len(content)),
		SHA256: hex.EncodeToString(sum[:]),
		Secret: secret,
	})
	entries[backupManifestFilename], _ = json.Marshal(m)
}

func TestRestoreCorruptedAndMaliciousArchiveRejected(t *testing.T) {
	srcDir := t.TempDir()
	seedBackupTestHubDir(t, srcDir, "verify-bad")
	goodZip := filepath.Join(t.TempDir(), "good.zip")
	if _, err := CreateHubBackup(context.Background(), BackupOptions{Dir: srcDir, OutPath: goodZip}); err != nil {
		t.Fatalf("CreateHubBackup: %v", err)
	}

	cases := []struct {
		name       string
		wantErr    string
		checkDry   bool
		mutateFunc func(entries map[string][]byte, extraHeaders *[]zip.FileHeader)
	}{
		{
			name:    "missing_manifest",
			wantErr: "missing manifest.json",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				delete(entries, backupManifestFilename)
			},
		},
		{
			name:    "corrupt_manifest_json",
			wantErr: "parse manifest.json",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				entries[backupManifestFilename] = []byte("{broken")
			},
		},
		{
			name:    "unsupported_format_version",
			wantErr: "unsupported backup format_version",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				var m BackupManifest
				_ = json.Unmarshal(entries[backupManifestFilename], &m)
				m.FormatVersion = 99
				entries[backupManifestFilename], _ = json.Marshal(m)
			},
		},
		{
			name:    "tampered_file_sha256_mismatch",
			wantErr: "sha256 mismatch",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				b := append([]byte(nil), entries["router/memory/instructions.md"]...)
				b[0] ^= 0xff
				entries["router/memory/instructions.md"] = b
			},
		},
		{
			name:    "truncated_db_size_mismatch",
			wantErr: "size mismatch",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				entries["herd.db"] = entries["herd.db"][:len(entries["herd.db"])-16]
			},
		},
		{
			name:    "missing_declared_file",
			wantErr: "missing file declared in manifest.json",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				delete(entries, "router/dreams/2026-12-30.md")
			},
		},
		{
			name:    "undeclared_extra_file",
			wantErr: "undeclared file",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				entries["router/memory/sneaky.md"] = []byte("undeclared")
			},
		},
		{
			name:    "secrets_json_when_include_secrets_false",
			wantErr: "include_secrets is false",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "secrets.json", []byte(`{"x":"1"}`), true)
			},
		},
		{
			name:    "secrets_dir_when_include_secrets_false",
			wantErr: "include_secrets is false",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "secrets/github.pat", []byte("ghp_evil"), true)
			},
		},
		{
			name:    "zip_slip_dotdot_root",
			wantErr: "manifest validation failed",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "../escape.txt", []byte("evil"), false)
			},
		},
		{
			name:    "zip_slip_dotdot_nested",
			wantErr: "manifest validation failed",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "router/memory/../../escape.txt", []byte("evil"), false)
			},
		},
		{
			name:    "zip_slip_backslash",
			wantErr: "backslash",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, `router\memory\..\escape.txt`, []byte("evil"), false)
			},
		},
		{
			name:    "zip_slip_absolute_unix",
			wantErr: "absolute path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "/etc/passwd", []byte("evil"), false)
			},
		},
		{
			name:    "zip_slip_windows_drive",
			wantErr: "absolute path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "C:/Windows/win.ini", []byte("evil"), false)
			},
		},
		{
			name:    "symlink_entry_mode",
			wantErr: "forbidden symlink",
			mutateFunc: func(_ map[string][]byte, extraHeaders *[]zip.FileHeader) {
				hdr := zip.FileHeader{Name: "router/memory/evil-link.md"}
				hdr.SetMode(os.ModeSymlink | 0o777)
				*extraHeaders = append(*extraHeaders, hdr)
			},
		},
		{
			name:    "symlink_entry_unix_external_attrs",
			wantErr: "forbidden symlink",
			mutateFunc: func(_ map[string][]byte, extraHeaders *[]zip.FileHeader) {
				hdr := zip.FileHeader{
					Name:          "router/skills/evil-link",
					ExternalAttrs: 0o120777 << 16,
				}
				*extraHeaders = append(*extraHeaders, hdr)
			},
		},
		{
			name:    "disallowed_hubs_json",
			wantErr: "disallowed path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "hubs.json", []byte("[]"), false)
			},
		},
		{
			name:    "disallowed_custom_css",
			wantErr: "disallowed path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "custom.css", []byte("body{}"), false)
			},
		},
		{
			name:    "disallowed_agents_config",
			wantErr: "disallowed path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "agents/custom.json", []byte("{}"), false)
			},
		},
		{
			name:    "disallowed_plugins_config",
			wantErr: "disallowed path",
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				addManifestEntry(entries, "plugins/demo/config.json", []byte("{}"), false)
			},
		},
		{
			name:     "corrupt_sqlite_with_matching_sha256",
			wantErr:  "integrity",
			checkDry: true,
			mutateFunc: func(entries map[string][]byte, _ *[]zip.FileHeader) {
				garbage := []byte("not a valid sqlite database file")
				sum := sha256.Sum256(garbage)
				entries["herd.db"] = garbage
				var m BackupManifest
				_ = json.Unmarshal(entries[backupManifestFilename], &m)
				for i := range m.Files {
					if m.Files[i].Path == "herd.db" {
						m.Files[i].Size = int64(len(garbage))
						m.Files[i].SHA256 = hex.EncodeToString(sum[:])
					}
				}
				entries[backupManifestFilename], _ = json.Marshal(m)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			badZip := filepath.Join(t.TempDir(), tc.name+".zip")
			rewriteBackupTestZip(t, goodZip, badZip, tc.mutateFunc)
			targetDir := filepath.Join(t.TempDir(), "target")
			if tc.checkDry {
				if _, err := RestoreHubBackup(context.Background(), RestoreOptions{
					Dir:         targetDir,
					ArchivePath: badZip,
					DryRun:      true,
				}); err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
					t.Fatalf("dry-run expected error containing %q, got %v", tc.wantErr, err)
				}
			}
			if _, err := RestoreHubBackup(context.Background(), RestoreOptions{
				Dir:         targetDir,
				ArchivePath: badZip,
			}); err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantErr)) {
				t.Fatalf("restore expected error containing %q, got %v", tc.wantErr, err)
			}
			if _, statErr := os.Stat(filepath.Join(targetDir, "herd.db")); !os.IsNotExist(statErr) {
				t.Fatalf("failed restore left herd.db behind in %s", targetDir)
			}
		})
	}
}

func TestRestoreHubLockGuardDryRunPreBackupAndIdempotency(t *testing.T) {
	srcDir := t.TempDir()
	seedBackupTestHubDir(t, srcDir, "guard-test")
	arcPath := filepath.Join(t.TempDir(), "hub.zip")
	if _, err := CreateHubBackup(context.Background(), BackupOptions{Dir: srcDir, OutPath: arcPath}); err != nil {
		t.Fatalf("CreateHubBackup: %v", err)
	}

	targetDir := filepath.Join(t.TempDir(), "fresh-target")

	// 1. Dry-run against missing target dir verifies and writes zero bytes.
	dry1, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
		DryRun:      true,
	})
	if err != nil {
		t.Fatalf("dry-run fresh: %v", err)
	}
	if !dry1.DryRun || dry1.HubRunning || dry1.TargetHasData || dry1.VerifiedFiles == 0 {
		t.Fatalf("unexpected dry-run result: %+v", dry1)
	}
	if _, err := os.Stat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not create targetDir %s", targetDir)
	}

	// 2. Held hub.lock blocks restore EVEN WITH --force.
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireHubDirLock(targetDir)
	if err != nil {
		t.Fatalf("acquireHubDirLock: %v", err)
	}
	dryRunning, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
		DryRun:      true,
	})
	if err != nil {
		lock.Close()
		t.Fatalf("dry-run while locked: %v", err)
	}
	if !dryRunning.HubRunning {
		lock.Close()
		t.Fatalf("expected HubRunning=true when hub.lock held, got %+v", dryRunning)
	}
	if _, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
		Force:       true,
	}); err == nil || !strings.Contains(err.Error(), "running") {
		lock.Close()
		t.Fatalf("expected running-hub rejection even with --force, got %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	// 3. First restore into empty dir succeeds without --force.
	res1, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
	})
	if err != nil {
		t.Fatalf("restore #1: %v", err)
	}
	if res1.PreRestoreBackup != "" {
		t.Fatalf("expected no pre-restore backup on empty dir, got %q", res1.PreRestoreBackup)
	}

	// 4. Second restore without --force is refused cleanly.
	if _, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
	}); err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("expected --force guard on non-empty target, got %v", err)
	}

	// 5. Dirty target with stray files and stale WAL/SHM junk; --force backs up and cleans.
	_ = os.WriteFile(filepath.Join(targetDir, "router", "memory", "stray.md"), []byte("gone"), 0o600)
	_ = os.WriteFile(filepath.Join(targetDir, "router", "dreams", "stray.md"), []byte("gone"), 0o600)
	_ = os.WriteFile(filepath.Join(targetDir, "router", "skills", "stray.md"), []byte("gone"), 0o600)
	_ = os.WriteFile(filepath.Join(targetDir, "herd.db-wal"), []byte("corrupt wal"), 0o600)
	_ = os.WriteFile(filepath.Join(targetDir, "herd.db-shm"), []byte("corrupt shm"), 0o600)

	res2, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
		Force:       true,
	})
	if err != nil {
		t.Fatalf("restore #2 (--force): %v", err)
	}
	if res2.PreRestoreBackup == "" {
		t.Fatal("expected pre-restore backup path on overwrite")
	}
	assertMode0600(t, res2.PreRestoreBackup)
	for _, gone := range []string{
		"herd.db-wal",
		"herd.db-shm",
		"router/memory/stray.md",
		"router/dreams/stray.md",
		"router/skills/stray.md",
	} {
		if _, err := os.Stat(filepath.Join(targetDir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Fatalf("expected stale %q removed after idempotent restore", gone)
		}
	}
	if err := verifySQLiteIntegrity(filepath.Join(targetDir, "herd.db")); err != nil {
		t.Fatalf("integrity_check after restore #2: %v", err)
	}

	// 6. Corrupt herd.db on disk -> --force creates raw forensic pre-restore backup and recovers.
	if err := os.WriteFile(filepath.Join(targetDir, "herd.db"), []byte("corrupted-disk-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	res3, err := RestoreHubBackup(context.Background(), RestoreOptions{
		Dir:         targetDir,
		ArchivePath: arcPath,
		Force:       true,
	})
	if err != nil {
		t.Fatalf("disaster recovery restore failed: %v", err)
	}
	if res3.PreRestoreBackup == "" {
		t.Fatal("expected forensic pre-restore backup on corrupt herd.db")
	}
	if err := verifySQLiteIntegrity(filepath.Join(targetDir, "herd.db")); err != nil {
		t.Fatalf("integrity_check after disaster recovery: %v", err)
	}
}

func TestRestoreRollbackOnMidSwapFailure(t *testing.T) {
	newSrc := t.TempDir()
	seedBackupTestHubDir(t, newSrc, "new-v2")
	_ = os.WriteFile(filepath.Join(newSrc, "token"), []byte("new-tok-v2\n"), 0o600)
	arcPath := filepath.Join(t.TempDir(), "new-v2.zip")
	if _, err := CreateHubBackup(context.Background(), BackupOptions{
		Dir:            newSrc,
		OutPath:        arcPath,
		IncludeSecrets: true,
	}); err != nil {
		t.Fatalf("CreateHubBackup(new-v2): %v", err)
	}

	cases := []struct {
		name      string
		failPhase string
		failRel   string
	}{
		{name: "fail_before_rename_router_skills", failPhase: "before-rename", failRel: "router/skills"},
		{name: "fail_before_install_router_dreams", failPhase: "before-install", failRel: "router/dreams"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			targetDir := t.TempDir()
			seedBackupTestHubDir(t, targetDir, "original-v1")
			if err := os.WriteFile(filepath.Join(targetDir, "token"), []byte("orig-tok-v1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			// Keep an uncheckpointed row in herd.db-wal on target to verify WAL rollback too.
			liveDB, err := openDB(filepath.Join(targetDir, "herd.db"))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = liveDB.Exec(`PRAGMA wal_autocheckpoint=0`)
			if _, err := liveDB.Exec(`INSERT INTO kv(k,v) VALUES('wal_only','kept-on-rollback')`); err != nil {
				liveDB.Close()
				t.Fatal(err)
			}
			if err := liveDB.Close(); err != nil {
				t.Fatal(err)
			}

			injected := errors.New("injected mid-swap failure")
			_, err = restoreHubBackup(context.Background(), RestoreOptions{
				Dir:         targetDir,
				ArchivePath: arcPath,
				Force:       true,
			}, func(phase, rel string) error {
				if phase == tc.failPhase && rel == tc.failRel {
					return injected
				}
				return nil
			})
			if !errors.Is(err, injected) {
				t.Fatalf("expected injected error, got %v", err)
			}

			if err := verifySQLiteIntegrity(filepath.Join(targetDir, "herd.db")); err != nil {
				t.Fatalf("rolled back herd.db failed integrity_check: %v", err)
			}
			rdb, err := openReadOnlyDB(filepath.Join(targetDir, "herd.db"), nil)
			if err != nil {
				t.Fatal(err)
			}
			var tag, walOnly string
			err1 := rdb.QueryRow(`SELECT v FROM kv WHERE k='tag'`).Scan(&tag)
			err2 := rdb.QueryRow(`SELECT v FROM kv WHERE k='wal_only'`).Scan(&walOnly)
			rdb.Close()
			if err1 != nil || tag != "original-v1" {
				t.Fatalf("herd.db tag after rollback = %q (err=%v), want original-v1", tag, err1)
			}
			if err2 != nil || walOnly != "kept-on-rollback" {
				t.Fatalf("herd.db wal_only after rollback = %q (err=%v), want kept-on-rollback", walOnly, err2)
			}

			for rel, want := range map[string]string{
				"router/memory/instructions.md":     "original-v1",
				"router/dreams/2026-12-30.md":       "original-v1",
				"router/skills/demo-skill/SKILL.md": "original-v1",
				"token":                             "orig-tok-v1",
			} {
				raw, err := os.ReadFile(filepath.Join(targetDir, filepath.FromSlash(rel)))
				if err != nil || !strings.Contains(string(raw), want) {
					t.Fatalf("%s after rollback = %q (err=%v), want substring %q", rel, string(raw), err, want)
				}
			}

			// Pre-restore backup was created and no temp staging/rollback dirs remain.
			bkEntries, err := os.ReadDir(filepath.Join(targetDir, backupPreRestoreSubdir))
			if err != nil || len(bkEntries) != 1 {
				t.Fatalf("expected 1 pre-restore backup, got entries=%v err=%v", bkEntries, err)
			}
			rootEntries, err := os.ReadDir(targetDir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range rootEntries {
				if strings.HasPrefix(e.Name(), ".restore-stage-") || strings.HasPrefix(e.Name(), ".restore-prev-") {
					t.Fatalf("leftover temp dir after rollback: %s", e.Name())
				}
			}
		})
	}
}

func TestCLIBackupAndRestoreFlags(t *testing.T) {
	// Help flags succeed and contain zero removed upstream flags/paths.
	var helpOut bytes.Buffer
	for _, flagTok := range []string{"-h", "--help"} {
		helpOut.Reset()
		if err := runBackupCLI([]string{flagTok}, &helpOut, &helpOut); err != nil {
			t.Fatalf("backup %s: %v", flagTok, err)
		}
		if !strings.Contains(helpOut.String(), "collie backup") || !strings.Contains(helpOut.String(), "--include-secrets") || !strings.Contains(helpOut.String(), "--data-dir") {
			t.Fatalf("unexpected backup help:\n%s", helpOut.String())
		}
		for _, forbid := range []string{"--adopt", "--socket", "peer", "hubs.json", "plugins", "agents", "providers", "custom.css"} {
			if strings.Contains(helpOut.String(), forbid) {
				t.Fatalf("backup help leaked stripped term %q:\n%s", forbid, helpOut.String())
			}
		}

		helpOut.Reset()
		if err := runRestoreCLI([]string{flagTok}, &helpOut, &helpOut); err != nil {
			t.Fatalf("restore %s: %v", flagTok, err)
		}
		if !strings.Contains(helpOut.String(), "collie restore") || !strings.Contains(helpOut.String(), "--verify-only") || !strings.Contains(helpOut.String(), "--data-dir") {
			t.Fatalf("unexpected restore help:\n%s", helpOut.String())
		}
		for _, forbid := range []string{"--adopt", "--socket", "peer", "hubs.json", "plugins", "agents", "providers", "custom.css"} {
			if strings.Contains(helpOut.String(), forbid) {
				t.Fatalf("restore help leaked stripped term %q:\n%s", forbid, helpOut.String())
			}
		}
	}

	// Removed upstream flags must be rejected as unknown flags.
	for _, bad := range [][]string{
		{"dummy.zip", "--adopt"},
		{"dummy.zip", "--socket", "/tmp/x.sock"},
	} {
		if err := runRestoreCLI(bad, io.Discard, io.Discard); err == nil {
			t.Fatalf("expected removed flag %v to be rejected", bad)
		}
	}

	// Missing archive and conflicting flags rejected.
	if err := runRestoreCLI(nil, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for missing restore archive")
	}
	if err := runBackupCLI([]string{"--out", "a.zip", "-o", "b.zip"}, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for conflicting --out and -o")
	}
	if err := runBackupCLI([]string{"--dir", "d1", "--data-dir", "d2"}, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for conflicting --dir and --data-dir")
	}
	if err := runBackupCLI([]string{"--out", "a.zip", "pos.zip"}, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for both --out and positional arg")
	}
	if err := runBackupCLI([]string{"a.zip", "b.zip"}, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for extra positional args")
	}
	if err := runRestoreCLI([]string{"a.zip", "--dir", "d1", "--data-dir", "d2"}, io.Discard, io.Discard); err == nil {
		t.Fatal("expected error for conflicting restore --dir and --data-dir")
	}

	// Remote node directory gives actionable guidance error.
	nodeDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(nodeDir, "node.json"), []byte(`{"hub":"http://198.51.100.1:7788","token":"tok"}`), 0o600)
	if err := runBackupCLI([]string{"--data-dir", nodeDir}, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "remote node") {
		t.Fatalf("expected remote node guidance error, got %v", err)
	}

	// Full CLI round-trip with -o, --data-dir, --include-secrets, --json, --verify-only, --dry-run, --force.
	srcDir := t.TempDir()
	seedBackupTestHubDir(t, srcDir, "cli-rt")
	_ = os.WriteFile(filepath.Join(srcDir, "token"), []byte("cli-secret-tok\n"), 0o600)

	outZip := filepath.Join(t.TempDir(), "cli.zip")
	var outBuf bytes.Buffer
	if err := runBackupCLI([]string{"--data-dir", srcDir, "-o", outZip, "--include-secrets", "--json"}, &outBuf, &outBuf); err != nil {
		t.Fatalf("runBackupCLI: %v\n%s", err, outBuf.String())
	}
	var bkRes BackupResult
	if err := json.Unmarshal(outBuf.Bytes(), &bkRes); err != nil || !bkRes.OK || !bkRes.IncludeSecrets || bkRes.ArchivePath != outZip {
		t.Fatalf("unexpected backup JSON: %s (err=%v)", outBuf.String(), err)
	}

	dstDir := filepath.Join(t.TempDir(), "cli-restored")
	outBuf.Reset()
	if err := runRestoreCLI([]string{outZip, "--data-dir", dstDir, "--verify-only", "--json"}, &outBuf, &outBuf); err != nil {
		t.Fatalf("runRestoreCLI(--verify-only): %v", err)
	}
	var verifyRes RestoreResult
	if err := json.Unmarshal(outBuf.Bytes(), &verifyRes); err != nil || !verifyRes.OK || !verifyRes.DryRun {
		t.Fatalf("unexpected verify-only JSON: %s (err=%v)", outBuf.String(), err)
	}
	if _, err := os.Stat(dstDir); !os.IsNotExist(err) {
		t.Fatalf("--verify-only must not create %s", dstDir)
	}

	outBuf.Reset()
	if err := runRestoreCLI([]string{outZip, "--dir", dstDir, "--dry-run"}, &outBuf, &outBuf); err != nil {
		t.Fatalf("runRestoreCLI(--dry-run): %v", err)
	}
	if !strings.Contains(outBuf.String(), "SQLite integrity_check OK") {
		t.Fatalf("unexpected dry-run text:\n%s", outBuf.String())
	}

	outBuf.Reset()
	if err := runRestoreCLI([]string{outZip, "--data-dir", dstDir}, &outBuf, &outBuf); err != nil {
		t.Fatalf("runRestoreCLI(restore): %v", err)
	}
	if !strings.Contains(outBuf.String(), "Restore completed:") {
		t.Fatalf("unexpected restore text:\n%s", outBuf.String())
	}
	if got, err := os.ReadFile(filepath.Join(dstDir, "token")); err != nil || strings.TrimSpace(string(got)) != "cli-secret-tok" {
		t.Fatalf("restored token mismatch: %q err=%v", string(got), err)
	}
}
