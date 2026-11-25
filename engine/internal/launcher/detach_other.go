//go:build !windows

package launcher

import "syscall"

func detachedSysProcAttr() *syscall.SysProcAttr {
	return nil
}
