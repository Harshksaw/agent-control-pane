//go:build !unix

package contextslot

// freeBytes does not know: an ENOSPC while writing still fails the upload.
func freeBytes(string) (uint64, bool) { return 0, false }
