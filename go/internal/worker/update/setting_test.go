package update

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A missing file is on (D-033). A file that is there but cannot be read, or
// holds neither word, is off, with an error to report: failing towards "on"
// would undo an owner's "off" (#121 LOW-2).
func TestLoadAutoUpdate(t *testing.T) {
	for name, tc := range map[string]struct {
		content *string // nil: no file
		on      bool
		bad     bool
	}{
		"file missing":    {content: nil, on: true},
		"on":              {content: ptr("on\n"), on: true},
		"off":             {content: ptr("off\n"), on: false},
		"off, by hand":    {content: ptr("  off  \r\n"), on: false},
		"corrupt":         {content: ptr("of"), on: false, bad: true},
		"empty":           {content: ptr(""), on: false, bad: true},
		"garbage":         {content: ptr("\x00\xff\xfe"), on: false, bad: true},
		"something else":  {content: ptr("disabled"), on: false, bad: true},
		"far too long":    {content: ptr(string(make([]byte, 200))), on: false, bad: true},
		"off, then noise": {content: ptr("off\nmore"), on: false, bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.content != nil {
				if err := os.WriteFile(filepath.Join(dir, AutoUpdateFile), []byte(*tc.content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			on, err := LoadAutoUpdate(dir)
			if on != tc.on || (err != nil) != tc.bad {
				t.Fatalf("LoadAutoUpdate = %v, %v; want %v, error %v", on, err, tc.on, tc.bad)
			}
		})
	}
}

func TestLoadAutoUpdateFailsOffWhenTheFileCannotBeRead(t *testing.T) {
	t.Run("directory instead of a file", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, AutoUpdateFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if on, err := LoadAutoUpdate(dir); on || err == nil {
			t.Fatalf("LoadAutoUpdate = %v, %v; want off with an error", on, err)
		}
	})
	t.Run("permission denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads any file")
		}
		dir := t.TempDir()
		path := filepath.Join(dir, AutoUpdateFile)
		if err := os.WriteFile(path, []byte("on\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if on, err := LoadAutoUpdate(dir); on || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("LoadAutoUpdate = %v, %v; want off with a permission error", on, err)
		}
	})
}

// An unreadable setting starts the Updater off and says why in the status
// until the owner sets it again; the reason names no path.
func TestAnUnreadableSettingIsOffAndSaysWhy(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	f.cfg.AutoUpdateOff, f.cfg.SettingUnreadable = true, true
	u := New(context.Background(), f.cfg, func(string) { t.Error("installed") })
	if st := u.Status(); st.Phase != PhaseUpToDate || st.AutoUpdate || st.Reason != ReasonSettingUnreadable {
		t.Fatalf("before a welcome: %+v", st)
	}
	st := phaseAfter(t, u, func() { u.Offer("v0.4.1") })
	if st.Phase != PhaseAutoUpdateOff || st.AutoUpdate || st.AutoUpdateLocked || st.Reason != ReasonSettingUnreadable {
		t.Fatalf("after the welcome: %+v", st)
	}
	if strings.Contains(st.Reason, f.state) || strings.Contains(st.Reason, "/") {
		t.Errorf("the reason names a path: %q", st.Reason)
	}
	// The owner sets it again: the file is good and the reason goes.
	if err := u.SetAutoUpdate(false); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.Phase != PhaseAutoUpdateOff || st.AutoUpdate || st.Reason != "" {
		t.Fatalf("after the owner set it: %+v", st)
	}
}

func ptr(s string) *string { return &s }

func TestSaveAutoUpdateRoundTrips(t *testing.T) {
	dir := t.TempDir()
	for _, on := range []bool{false, true, false} {
		if err := SaveAutoUpdate(dir, on); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadAutoUpdate(dir); err != nil || got != on {
			t.Fatalf("saved %v, loaded %v, %v", on, got, err)
		}
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("the state directory holds %d entries, want only %s", len(entries), AutoUpdateFile)
	}
}

// Turning auto-update off from the dashboard holds a newer release back and
// is recorded; turning it on again installs it at once, as a welcome would.
func TestSetAutoUpdateChangesTheUpdaterLive(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	f.cfg.AutoUpdateOff = true
	ready := make(chan string, 1)
	u := New(context.Background(), f.cfg, func(v string) { ready <- v })
	if st := phaseAfter(t, u, func() { u.Offer("v0.4.1") }); st.Phase != PhaseAutoUpdateOff || st.AutoUpdate || st.AutoUpdateLocked {
		t.Fatalf("after the welcome: %+v", st)
	}

	if err := u.SetAutoUpdate(false); err != nil {
		t.Fatal(err)
	}
	if on, err := LoadAutoUpdate(f.state); err != nil || on {
		t.Fatalf("file = %v, %v; want off", on, err)
	}
	if st := u.Status(); st.Phase != PhaseAutoUpdateOff || st.AutoUpdate {
		t.Fatalf("after off: %+v", st)
	}

	st := phaseAfter(t, u, func() {
		if err := u.SetAutoUpdate(true); err != nil {
			t.Fatal(err)
		}
	})
	if st.Phase != PhaseRestarting || !st.AutoUpdate {
		t.Fatalf("after on: %+v", st)
	}
	select {
	case v := <-ready:
		if v != "v0.4.1" {
			t.Errorf("ready(%q)", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("turning auto-update on did not install the offered release")
	}
	if on, err := LoadAutoUpdate(f.state); err != nil || !on {
		t.Fatalf("file = %v, %v; want on", on, err)
	}
}

// With RO_AUTO_UPDATE=off the dashboard changes nothing: no file, no
// install, and the status says the machine holds it.
func TestSetAutoUpdateIsRefusedWhenTheMachineLocksIt(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	f.cfg.AutoUpdateLocked = true
	u := New(context.Background(), f.cfg, func(string) { t.Error("installed") })
	if st := phaseAfter(t, u, func() { u.Offer("v0.4.1") }); st.Phase != PhaseAutoUpdateOff || st.AutoUpdate || !st.AutoUpdateLocked {
		t.Fatalf("after the welcome: %+v", st)
	}
	if err := u.SetAutoUpdate(true); !errors.Is(err, ErrAutoUpdateLocked) {
		t.Fatalf("SetAutoUpdate(true) = %v, want ErrAutoUpdateLocked", err)
	}
	if _, err := os.Stat(filepath.Join(f.state, AutoUpdateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a locked worker wrote %s: %v", AutoUpdateFile, err)
	}
	if st := u.Status(); st.Phase != PhaseAutoUpdateOff || st.AutoUpdate || !st.AutoUpdateLocked {
		t.Fatalf("after the refusal: %+v", st)
	}
	if got := mustVersion(t, f.binary); got != "v0.4.0" {
		t.Errorf("ro-worker changed to %s", got)
	}
}

// A setting that cannot be saved is not applied either.
func TestSetAutoUpdateKeepsTheSettingWhenItCannotBeSaved(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	u := New(context.Background(), f.cfg, func(string) {})
	if err := os.Chmod(f.state, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.state, 0o755) })
	if err := u.SetAutoUpdate(false); err == nil {
		t.Fatal("SetAutoUpdate saved into a read-only directory")
	}
	if st := u.Status(); !st.AutoUpdate {
		t.Fatalf("the unsaved setting was applied: %+v", st)
	}
}

// The setting may change while welcomes and checks run on other goroutines.
func TestSetAutoUpdateIsRaceFree(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.2")
	u := New(context.Background(), f.cfg, func(string) {})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for j := range 20 {
				switch (i + j) % 3 {
				case 0:
					_ = u.SetAutoUpdate(j%2 == 0)
				case 1:
					u.Offer("v0.4.1")
				default:
					_ = u.Status()
				}
			}
		})
	}
	wg.Wait()
	if err := u.SetAutoUpdate(false); err != nil {
		t.Fatal(err)
	}
	if st := u.Status(); st.AutoUpdate {
		t.Fatalf("last setting was off: %+v", st)
	}
}

// Documents today's behaviour, held for the owner's decision (#121 LOW-4):
// turning auto-update off while a release is downloading does not stop it.
// The download finishes, the new binary goes in and the worker restarts,
// whether auto-update or the owner's Update now started it. Meanwhile the
// status says downloading, with auto-update off.
func TestTurningAutoUpdateOffDoesNotStopADownload(t *testing.T) {
	for name, start := range map[string]func(*Updater){
		"started by auto-update": func(u *Updater) { u.Offer("v0.4.1") },
		"started by Update now": func(u *Updater) {
			u.Offer("v0.4.1")
			u.Recheck(true)
		},
	} {
		t.Run(name, func(t *testing.T) {
			priv, pub := keys(t)
			rel := newRelease(t, priv, "v0.4.1", "v0.4.1")
			asked, gate := make(chan struct{}, 1), make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				path := strings.TrimPrefix(req.URL.Path, "/downloads/")
				if strings.HasSuffix(path, ".tar.gz") {
					asked <- struct{}{}
					<-gate
				}
				b, ok := rel.files[path]
				if !ok {
					http.NotFound(w, req)
					return
				}
				_, _ = w.Write(b)
			}))
			t.Cleanup(srv.Close)
			f := newFixture(t, srv, pub, "v0.4.0")
			if name == "started by Update now" {
				f.cfg.AutoUpdateOff = true
			}
			ready := make(chan string, 1)
			u := New(context.Background(), f.cfg, func(v string) { ready <- v })
			start(u)
			select {
			case <-asked:
			case <-time.After(5 * time.Second):
				t.Fatal("the download did not start")
			}

			if err := u.SetAutoUpdate(false); err != nil {
				t.Fatal(err)
			}
			if st := u.Status(); st.Phase != PhaseDownloading || st.AutoUpdate {
				t.Fatalf("while downloading, after off: %+v", st)
			}

			close(gate)
			select {
			case v := <-ready:
				if v != "v0.4.1" {
					t.Fatalf("ready(%q)", v)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("the download did not finish")
			}
			if st := u.Status(); st.Phase != PhaseRestarting || st.AutoUpdate {
				t.Fatalf("after the download: %+v", st)
			}
			if got := mustVersion(t, f.binary); got != "v0.4.1" {
				t.Errorf("ro-worker is %s, want v0.4.1", got)
			}
		})
	}
}
