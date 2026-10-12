package connection

import "syscall"

// tcpNotSentLowat is TCP_NOTSENT_LOWAT from linux/tcp.h. It is not in the
// syscall package, and its value is fixed by the kernel ABI.
const tcpNotSentLowat = 0x19

// limitUnsent caps how many bytes the kernel holds for the connection that it
// has not sent yet. Without a cap the send buffer can grow to megabytes, and
// a heartbeat written after them waits behind all of it, however urgently the
// writer picked it. With the cap, the backlog stays in the worker's own
// queues, where control frames go first.
func limitUnsent(c syscall.RawConn) error {
	var sockErr error
	err := c.Control(func(fd uintptr) {
		sockErr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, tcpNotSentLowat, unsentLimit)
	})
	if err != nil {
		return err
	}
	return sockErr
}
