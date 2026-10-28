//go:build !linux

package files

// hasACL finds no POSIX ACL here: the worker reads them on Linux only.
func hasACL(string) (bool, error) { return false, nil }
