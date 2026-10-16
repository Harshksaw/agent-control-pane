//go:build unix && !linux

package supervisor

// Without /proc the environment tag cannot be read, so nothing is ever
// signalled on the tag's evidence and leftovers cannot be listed. Stops on
// these hosts are unverified (design §5, platforms).

func procfs() bool { return false }

func groupMembers(int) []int { return nil }

func hasTag(int, string) bool { return false }

// Tagged lists the live processes carrying executionID's tag. It is always
// empty without /proc.
func Tagged(string) []int { return nil }

func tagged(string) []int { return nil }
