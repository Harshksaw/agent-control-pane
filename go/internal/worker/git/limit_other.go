//go:build !linux

package git

// limitMemory does nothing off Linux: core.bigFileThreshold alone bounds a
// diff's memory there.
func limitMemory(int, uint64) {}
