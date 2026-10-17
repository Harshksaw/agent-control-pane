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
	// Containment is what executions run in, when ManagedRuns is true.
	Containment Kind
	// Reason explains a refusal or a limitation.
	Reason string
}
