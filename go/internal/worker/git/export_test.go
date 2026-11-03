package git

// HardenedEnvForTest exposes hardenedEnv.
var HardenedEnvForTest = hardenedEnv

// SetMemoryLimitForTest sets the diff's address-space limit until the
// returned function restores it.
func SetMemoryLimitForTest(n uint64) (restore func()) {
	old := memoryLimit
	memoryLimit = n
	return func() { memoryLimit = old }
}
