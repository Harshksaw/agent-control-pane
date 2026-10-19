//go:build !unix

package main

import "errors"

// reexec is not supported here; the service manager restarts the worker.
func reexec(string) error {
	return errors.New("updated; restart ro-worker to run the new version")
}
