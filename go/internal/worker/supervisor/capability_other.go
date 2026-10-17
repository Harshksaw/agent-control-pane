//go:build unix && !linux

package supervisor

import "context"

// HostProbe is how ForHost inspects the host. Without Linux cgroups there
// is nothing to probe.
type HostProbe struct{}

// SystemdScope is only available on Linux.
type SystemdScope struct{}

// ForHost returns the labelled process-group fallback: a run works, and its
// stops are reported as unverified (design §1, platforms).
func ForHost(_ context.Context, _ HostProbe, _ *SystemdScope, t StopTimings) (Containment, Capability) {
	return NewProcessGroup(t), Capability{
		ManagedRuns: true,
		Containment: KindProcessGroup,
		Reason:      "no cgroups on this platform: process-group fallback, stops are not verified",
	}
}
