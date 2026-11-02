//go:build !linux

package hometools

import "net"

// Supported reports whether this platform can check a Home socket peer:
// SO_PEERCRED and /proc are Linux's. Elsewhere the worker offers no Home.
const Supported = false

func peer(*net.UnixConn) (uid, pid int, err error) { return 0, 0, errUnsupported }

func parent(int) (int, error) { return 0, errUnsupported }
