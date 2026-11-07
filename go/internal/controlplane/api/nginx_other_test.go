//go:build !linux

package api_test

import "syscall"

// nginxProcAttr has no parent-death signal outside Linux.
func nginxProcAttr() *syscall.SysProcAttr { return nil }
