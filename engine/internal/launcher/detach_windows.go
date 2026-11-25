//go:build windows

package launcher

import "syscall"

const (
	detachedProcess = 0x00000008
	createNoWindow  = 0x08000000
)

func detachedSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: detachedProcess | createNoWindow}
}
