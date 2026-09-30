// Package leases will grant, renew, expire and revoke execution leases. Every
// lease carries a generation (fencing token); the control plane rejects any
// worker report whose lease generation is not current (Invariant 8). Not
// implemented.
package leases
