//go:build !linux && !android && !darwin && !freebsd && !windows

package app

import "syscall"

func controlBroadcast(_ string, _ string, _ syscall.RawConn) error {
	return nil
}
