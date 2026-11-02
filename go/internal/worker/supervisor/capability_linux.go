//go:build linux

package supervisor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// HostProbe is how ForHost inspects the host. The zero value probes the
// real one.
type HostProbe struct {
	Systemctl  string // default "systemctl"
	Loginctl   string // default "loginctl"
	SystemdRun string // default "systemd-run"
	// Booted reports whether systemd is the init system. Default: the
	// sd_booted check, /run/systemd/system exists.
	Booted func() bool
}

func (p HostProbe) withDefaults() HostProbe {
	if p.Systemctl == "" {
		p.Systemctl = "systemctl"
	}
	if p.Loginctl == "" {
		p.Loginctl = "loginctl"
	}
	if p.SystemdRun == "" {
		p.SystemdRun = "systemd-run"
	}
	if p.Booted == nil {
		p.Booted = func() bool {
			fi, err := os.Stat("/run/systemd/system")
			return err == nil && fi.IsDir()
		}
	}
	return p
}

// ForHost picks the containment for this host and says whether managed
// runs may be offered:
//   - with a user systemd manager and lingering on, and a test scope
//     starting, every execution gets a scope and stops are verified;
//   - on a systemd host without either, managed runs are refused with the
//     reason. The worker never silently falls back there;
//   - on a host without systemd, the labelled process-group fallback is
//     used, and stops are reported as unverified.
//
// TODO: a worker running as a system service with Delegate=yes could make
// scopes under its own unit instead of needing lingering (design §5). Not
// supported yet; such a worker is refused with the lingering reason.
func ForHost(ctx context.Context, p HostProbe, scope *SystemdScope, t StopTimings) (Containment, Capability) {
	p = p.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	if !p.Booted() {
		return NewProcessGroup(t), Capability{
			ManagedRuns: true,
			Containment: KindProcessGroup,
			Reason:      "no systemd: process-group fallback, stops are not verified",
		}
	}
	c := Capability{}
	if out, err := exec.CommandContext(ctx, p.Systemctl, "--user", "show", "-p", "Version", "--value").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		c.UserSystemd = true
	} else {
		c.Reason = "isolation unavailable: no user systemd manager answers (run the worker in a user session with lingering on)"
		return nil, c
	}
	name := strconv.Itoa(os.Getuid())
	if u, err := user.Current(); err == nil {
		name = u.Username
	}
	if out, err := exec.CommandContext(ctx, p.Loginctl, "show-user", name, "-p", "Linger", "--value").Output(); err == nil && strings.TrimSpace(string(out)) == "yes" {
		c.Lingering = true
	} else {
		c.Reason = "isolation unavailable: enable lingering (loginctl enable-linger " + name + "), or a run would end with the user's last session"
		return nil, c
	}
	if scope == nil {
		scope = NewSystemdScope("", 0, t)
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	probe := scope.Prefix + "probe-" + hex.EncodeToString(b[:]) + ".scope"
	if out, err := exec.CommandContext(ctx, p.SystemdRun, "--user", "--scope", "--quiet", "--unit="+probe, "--", "true").CombinedOutput(); err != nil {
		c.Reason = "isolation unavailable: cannot start a systemd scope: " + strings.TrimSpace(string(out))
		return nil, c
	}
	c.ManagedRuns, c.VerifiedStops, c.Containment = true, true, KindSystemdScope
	c.CgroupKill = hasCgroupKill(cgroupOf(os.Getpid()))
	return scope, c
}

// hasCgroupKill reports whether cg has cgroup.kill. The root cgroup has
// none, so the worker's own cgroup is asked: a scope's is like it.
func hasCgroupKill(cg string) bool {
	if cg == "" || cg == "/" {
		return false
	}
	_, err := os.Stat(filepath.Join(cgroupRoot, filepath.Clean("/"+cg), "cgroup.kill"))
	return err == nil
}
