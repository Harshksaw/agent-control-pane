package update

import (
	"context"
	"os"
	"testing"
	"time"
)

// phaseAfter offers target and returns the status once the Updater is idle.
func phaseAfter(t *testing.T, u *Updater, offer func()) Status {
	t.Helper()
	offer()
	deadline := time.After(10 * time.Second)
	for {
		u.mu.Lock()
		idle := !u.running
		u.mu.Unlock()
		if idle {
			return u.Status()
		}
		select {
		case <-deadline:
			t.Fatal("updater did not finish")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestStatusAfterAnOffer(t *testing.T) {
	priv, pub := keys(t)
	otherPriv, _ := keys(t)
	for name, tc := range map[string]struct {
		current, target string
		release         func() *fakeRelease
		mutate          func(*fixture)
		want            Phase
	}{
		"same version":    {current: "v0.4.1", target: "v0.4.1", want: PhaseUpToDate},
		"older server":    {current: "v0.4.1", target: "v0.4.0", want: PhaseUpToDate},
		"dev server":      {current: "v0.4.0", target: "0.0.0-dev", want: PhaseUpToDate},
		"dev worker":      {current: "0.0.0-dev", target: "v0.4.1", want: PhaseDevBuild},
		"no keys":         {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) { f.cfg.Keys = nil }, want: PhaseNoReleaseKey},
		"auto-update off": {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) { f.cfg.AutoUpdateOff = true }, want: PhaseAutoUpdateOff},
		"busy":            {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) { f.cfg.Busy = func() bool { return true } }, want: PhaseWaitingForRun},
		"wrong signature": {current: "v0.4.0", target: "v0.4.1", release: func() *fakeRelease { return newRelease(t, otherPriv, "v0.4.1", "v0.4.1") }, want: PhaseError},
		"missing release": {current: "v0.4.0", target: "v0.4.2", want: PhaseError},
		"installed":       {current: "v0.4.0", target: "v0.4.1", want: PhaseRestarting},
		"failed before": {current: "v0.4.0", target: "v0.4.1", mutate: func(f *fixture) {
			if err := saveState(f.state, State{Failed: []string{"v0.4.1"}}); err != nil {
				t.Fatal(err)
			}
		}, want: PhaseFailedHere},
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, priv, "v0.4.1", "v0.4.1")
			if tc.release != nil {
				rel = tc.release()
			}
			f := newFixture(t, rel.serve(t), pub, tc.current)
			if tc.mutate != nil {
				tc.mutate(f)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			u := New(ctx, f.cfg, func(string) {})
			st := phaseAfter(t, u, func() { u.Offer(tc.target) })
			if st.Phase != tc.want {
				t.Fatalf("phase = %q (%q), want %q", st.Phase, st.Reason, tc.want)
			}
			if st.Current != tc.current || st.Offered != tc.target {
				t.Errorf("versions = %q → %q, want %q → %q", st.Current, st.Offered, tc.current, tc.target)
			}
			if st.AutoUpdate == (tc.want == PhaseAutoUpdateOff) {
				t.Errorf("AutoUpdate = %v", st.AutoUpdate)
			}
		})
	}
}

func TestStatusWhenTheDirectoryIsNotWritable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write anywhere")
	}
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	if err := os.Chmod(f.dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.dir, 0o755) })
	u := New(context.Background(), f.cfg, func(string) {})
	if st := phaseAfter(t, u, func() { u.Offer("v0.4.1") }); st.Phase != PhaseNotWritable {
		t.Fatalf("phase = %q (%q)", st.Phase, st.Reason)
	}
}

// With auto-update off a welcome only reports; Recheck(true) is the owner's
// consent to this one update and installs it.
func TestRecheckInstallsWhenAutoUpdateIsOff(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	f.cfg.AutoUpdateOff = true
	ready := make(chan string, 1)
	u := New(context.Background(), f.cfg, func(v string) { ready <- v })

	if st := phaseAfter(t, u, func() { u.Offer("v0.4.1") }); st.Phase != PhaseAutoUpdateOff {
		t.Fatalf("after the welcome: %q", st.Phase)
	}
	if got := mustVersion(t, f.binary); got != "v0.4.0" {
		t.Fatalf("a welcome installed %s", got)
	}
	// Check-only: still reports, still installs nothing.
	if st := phaseAfter(t, u, func() { u.Recheck(false) }); st.Phase != PhaseAutoUpdateOff {
		t.Fatalf("after a check: %q", st.Phase)
	}
	if st := phaseAfter(t, u, func() { u.Recheck(true) }); st.Phase != PhaseRestarting {
		t.Fatalf("after Update now: %q (%q)", st.Phase, st.Reason)
	}
	select {
	case v := <-ready:
		if v != "v0.4.1" {
			t.Errorf("ready(%q)", v)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker was not told to restart")
	}
	if got := mustVersion(t, f.binary); got != "v0.4.1" {
		t.Errorf("ro-worker is %s", got)
	}
}

// Update now does not get around the rules a welcome follows.
func TestRecheckStillRefuses(t *testing.T) {
	priv, pub := keys(t)
	rel := newRelease(t, priv, "v0.4.1", "v0.4.1")
	for name, tc := range map[string]struct {
		current, offered string
		mutate           func(*fixture)
		want             Phase
	}{
		"downgrade": {current: "v0.4.2", offered: "v0.4.1", want: PhaseUpToDate},
		"dev build": {current: "0.0.0-dev", offered: "v0.4.1", want: PhaseDevBuild},
		"failed before": {current: "v0.4.0", offered: "v0.4.1", mutate: func(f *fixture) {
			if err := saveState(f.state, State{Failed: []string{"v0.4.1"}}); err != nil {
				t.Fatal(err)
			}
		}, want: PhaseFailedHere},
		"run active": {current: "v0.4.0", offered: "v0.4.1", mutate: func(f *fixture) { f.cfg.Busy = func() bool { return true } }, want: PhaseWaitingForRun},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, rel.serve(t), pub, tc.current)
			f.cfg.AutoUpdateOff = true
			if tc.mutate != nil {
				tc.mutate(f)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			u := New(ctx, f.cfg, func(string) { t.Error("installed") })
			u.Offer(tc.offered)
			if st := phaseAfter(t, u, func() { u.Recheck(true) }); st.Phase != tc.want {
				t.Fatalf("phase = %q (%q), want %q", st.Phase, st.Reason, tc.want)
			}
			if got := mustVersion(t, f.binary); got != tc.current {
				t.Errorf("ro-worker changed to %s", got)
			}
		})
	}
}

func TestWatchHearsEveryChange(t *testing.T) {
	priv, pub := keys(t)
	f := newFixture(t, newRelease(t, priv, "v0.4.1", "v0.4.1").serve(t), pub, "v0.4.0")
	var seen []Phase
	phases := make(chan Phase, 16)
	u := New(context.Background(), f.cfg, func(string) {})
	u.Watch(func(s Status) { phases <- s.Phase })
	u.Offer("v0.4.1")
	deadline := time.After(10 * time.Second)
	for len(seen) == 0 || seen[len(seen)-1] != PhaseRestarting {
		select {
		case p := <-phases:
			seen = append(seen, p)
		case <-deadline:
			t.Fatalf("saw %v", seen)
		}
	}
	if seen[0] != PhaseDownloading {
		t.Errorf("first change = %q, want downloading (saw %v)", seen[0], seen)
	}
}
