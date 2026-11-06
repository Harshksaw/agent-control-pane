// Package ids generates the opaque, globally unique identifiers used for every
// durable entity.
//
// Format: "<prefix>_<26 chars>", where the suffix is a ULID-style value (48-bit
// millisecond timestamp + 80 random bits) in lowercase Crockford base32. IDs
// sort roughly by creation time, which helps debugging, but callers must treat
// them as opaque and never parse meaning out of them.
//
// Database sequence numbers are never exposed as external identifiers.
package ids

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
)

// Prefix names the kind of entity an ID refers to.
type Prefix string

// Known prefixes. Add new ones here so the set stays reviewable in one place.
const (
	Project         Prefix = "proj"
	Objective       Prefix = "obj"
	WorkUnit        Prefix = "work"
	AgentRun        Prefix = "arun"
	Execution       Prefix = "exec"
	Worker          Prefix = "worker"
	WorkerSession   Prefix = "wsess"
	TerminalSession Prefix = "tsess"
	Lease           Prefix = "lease"
	Checkpoint      Prefix = "cp"
	Artifact        Prefix = "art"
	Event           Prefix = "evt"
	Decision        Prefix = "dec"
	Evidence        Prefix = "evid"

	// Accounts and worker joining (D-009, D-015).
	Account          Prefix = "acct"
	LoginSession     Prefix = "login"
	JoinCode         Prefix = "join"
	WorkerCredential Prefix = "wcred"

	// Supervised runs (proposed in docs/architecture/state-model.md).
	// AgentRun and Execution are listed above.
	ApprovalRequest Prefix = "appr"

	// A browser's request to start or end a terminal session (D-035). Held
	// in memory and named in ledger events; no table.
	TerminalRequest Prefix = "treq"

	// A file browser request to a worker (D-047). Held in memory only.
	FilesRequest Prefix = "freq"

	// An update command to a worker (D-056). Held in memory only.
	UpdateRequest Prefix = "ureq"

	// A run diff request to a worker (plan task A10). Held in memory only.
	DiffRequest Prefix = "dreq"

	// A context slot upload or removal on a worker (D-069). Held in memory only.
	ContextRequest Prefix = "creq"
)

// Known returns every prefix above. Tests use it to check that hand-written
// copies elsewhere, such as SQL CHECK constraints, name a real prefix.
func Known() []Prefix {
	return []Prefix{
		Project, Objective, WorkUnit, AgentRun, Execution, Worker, WorkerSession,
		TerminalSession, Lease, Checkpoint, Artifact, Event, Decision, Evidence,
		Account, LoginSession, JoinCode, WorkerCredential, ApprovalRequest,
		TerminalRequest, FilesRequest, UpdateRequest, DiffRequest, ContextRequest,
	}
}

const (
	alphabet  = "0123456789abcdefghjkmnpqrstvwxyz" // Crockford base32, lowercase
	suffixLen = 26
)

// New returns a new identifier with the given prefix.
func New(p Prefix) string {
	return NewAt(p, time.Now())
}

// NewAt returns a new identifier whose time component is t. Useful in tests
// that drive a fake clock; uniqueness still comes from the random component.
func NewAt(p Prefix, t time.Time) string {
	var b [16]byte
	ms := uint64(t.UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	binary.BigEndian.PutUint32(b[2:6], uint32(ms))
	if _, err := rand.Read(b[6:]); err != nil {
		// crypto/rand does not fail on supported platforms; if it does, carrying
		// on with a non-random ID would be worse than crashing.
		panic(fmt.Sprintf("ids: crypto/rand failed: %v", err))
	}
	return string(p) + "_" + encode(b)
}

// Valid reports whether s is a well-formed identifier with prefix p.
func Valid(p Prefix, s string) bool {
	rest, ok := strings.CutPrefix(s, string(p)+"_")
	if !ok || len(rest) != suffixLen {
		return false
	}
	// The first character carries only 3 bits (128 = 26*5 - 2).
	if strings.IndexByte(alphabet[:8], rest[0]) < 0 {
		return false
	}
	for i := 1; i < len(rest); i++ {
		if strings.IndexByte(alphabet, rest[i]) < 0 {
			return false
		}
	}
	return true
}

// encode writes 128 bits as 26 base32 characters, most significant first.
func encode(b [16]byte) string {
	hi := binary.BigEndian.Uint64(b[:8])
	lo := binary.BigEndian.Uint64(b[8:])
	var out [suffixLen]byte
	for i := suffixLen - 1; i >= 0; i-- {
		out[i] = alphabet[lo&0x1f]
		lo = lo>>5 | hi<<59
		hi >>= 5
	}
	return string(out[:])
}
