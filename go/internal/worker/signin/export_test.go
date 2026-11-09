package signin

import "testing"

// SetEUIDForTest makes the store take uid as the current user's, until
// the test ends.
func SetEUIDForTest(t *testing.T, uid int) {
	prev := geteuid
	geteuid = func() int { return uid }
	t.Cleanup(func() { geteuid = prev })
}
