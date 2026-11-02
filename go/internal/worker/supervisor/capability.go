package supervisor

// Capability says how this host can contain executions, and whether
// managed runs may be offered at all (design §5). The protocol advertises
// it (plan task A4); a worker that cannot offer them refuses dispatches with
// Reason.
type Capability struct {
	// UserSystemd is true if a user systemd manager answers.
	UserSystemd bool
	// Lingering is true if that manager outlives the user's login
	// sessions, so scopes survive a logout.
	Lingering bool
	// ManagedRuns is true if supervised runs may be offered.
	ManagedRuns bool
	// VerifiedStops is true if stops can be verified (a cgroup per
	// execution). The fallback's are not, and the UI says so.
	VerifiedStops bool
	// CgroupKill is true if a scope's cgroup can be emptied through
	// cgroup.kill (Linux 5.14+), which reaches processes of any user. The
	// run user needs it (D-049): the worker cannot signal them one by one.
	CgroupKill bool
	// Containment is what executions run in, when ManagedRuns is true.
	Containment Kind
	// Reason explains a refusal or a limitation.
	Reason string
}
