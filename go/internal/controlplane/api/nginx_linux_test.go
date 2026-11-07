package api_test

import "syscall"

// nginxProcAttr kills nginx when the test binary dies, so a timeout or a
// panic leaves no server behind.
func nginxProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
