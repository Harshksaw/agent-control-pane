package identity

import (
	"crypto/rand"
	"encoding/hex"
)

// NewInstanceID returns a random id for one ro-worker process, sent as
// WorkerHello.instance_id. Unlike the worker ID it is never persisted: each
// process start gets a new one. The control plane uses it to tell a
// reconnect of the same process from a second process with the same
// identity, such as a copied state directory on another machine, which it
// refuses while the first is connected (failure model F12).
func NewInstanceID() string {
	var b [16]byte
	// crypto/rand.Read never returns an error on supported platforms.
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
