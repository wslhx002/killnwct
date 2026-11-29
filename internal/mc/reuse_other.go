//go:build !linux && !android && !darwin && !freebsd

package mc

import "syscall"

func reuseControl(_ string, _ string, _ syscall.RawConn) error {
	return nil
}
