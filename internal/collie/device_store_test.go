package collie

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func deviceStoreAuth(t *testing.T) *Auth {
	t.Helper()
	db, err := openDB(filepath.Join(t.TempDir(), "herd.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	a := newAuth(db, "fixture")
	a.devices[hashToken("win-fixture")] = &Device{ID: "win", Kind: "machine"}
	return a
}

func pairedDevice(t *testing.T, a *Auth) (*Device, string) {
	t.Helper()
	code, _ := a.newCode("browser")
	d, token, _, err := a.redeem(code, "browser", "phone", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	return d, token
}

func TestDeviceStoreFailureAndRevokeRetry(t *testing.T) {
	t.Parallel()
	a := deviceStoreAuth(t)
	d, token := pairedDevice(t, a)
	life := a.credentialContext(d.Hash)
	if _, err := a.db.Exec(`CREATE TRIGGER fail_devices BEFORE INSERT ON kv WHEN NEW.k='devices' BEGIN SELECT RAISE(ABORT,'full'); END`); err != nil {
		t.Fatal(err)
	}
	code, _ := a.newCode("browser")
	if dev, tok, _, err := a.redeem(code, "browser", "new", "", "", ""); err == nil || tok != "" || dev != nil || len(a.devices) != 2 {
		t.Fatal("uncommitted binding")
	}
	if _, err := a.rename(d.ID, "changed"); err == nil {
		t.Fatal("rename succeeded")
	}
	if _, err := a.remove(d.ID); err == nil || !a.dirty || life.Err() == nil {
		t.Fatal("failed revocation not retained")
	}
	if _, dev := a.who(token); dev != nil {
		t.Fatal("revocation ignored")
	}
	if _, err := a.db.Exec("DROP TRIGGER fail_devices"); err != nil {
		t.Fatal(err)
	}
	if err := a.save(); err != nil || a.dirty {
		t.Fatal("retry failed")
	}
	if _, dev := newAuth(a.db, a.master).who(token); dev != nil {
		t.Fatal("revived after restart")
	}
}

func TestDeviceLateWriterCannotResurrect(t *testing.T) {
	t.Parallel()
	a := deviceStoreAuth(t)
	d, token := pairedDevice(t, a)
	a.mu.Lock()
	a.markDirtyLocked()
	a.mu.Unlock()
	life := a.credentialContext(d.Hash)
	// Occupy the only database connection until the old snapshot is in flight.
	conn, err := a.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	before := a.db.Stats().WaitCount
	done := make(chan error, 2)
	go func() { done <- a.save() }()
	deadline := time.Now().Add(3 * time.Second)
	for a.db.Stats().WaitCount == before {
		if time.Now().After(deadline) {
			t.Fatal("no pending writer")
		}
		time.Sleep(time.Millisecond)
	}
	go func() { _, err := a.remove(d.ID); done <- err }()
	select {
	case <-life.Done():
		if _, dev := a.who(token); dev != nil {
			t.Fatal("revoked token still accepted")
		}
	case <-time.After(time.Until(deadline)):
		t.Fatal("revoke blocked")
	}
	conn.Close()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if _, dev := newAuth(a.db, a.master).who(token); dev != nil {
		t.Fatal("old snapshot won")
	}
}

func TestDeviceConcurrentRenameAndRestart(t *testing.T) {
	t.Parallel()
	a := deviceStoreAuth(t)
	d, token := pairedDevice(t, a)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			a.who(token)
			a.noteMachineMeta("win", "linux", "/home", "win")
			a.save()
			if _, err := a.rename(d.ID, "mobile"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, dev := newAuth(a.db, a.master).who(token); dev == nil || dev.Name != "mobile" {
		t.Fatal("lost update")
	}
}
