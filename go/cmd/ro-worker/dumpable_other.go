//go:build !linux

package main

// notDumpable is Linux's: elsewhere there is nothing to set.
func notDumpable() error { return nil }
