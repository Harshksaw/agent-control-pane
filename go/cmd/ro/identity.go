package main

import "github.com/Harshksaw/agent-control-pane/go/internal/worker/identity"

// loadIdentity reads the local worker identity without creating one: a status
// command must not mint an identity as a side effect.
func loadIdentity(dir string) (string, error) {
	id, err := identity.Load(dir)
	return id.WorkerID, err
}
