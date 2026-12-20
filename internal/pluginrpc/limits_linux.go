//go:build linux

package pluginrpc

import (
	"syscall"
	"unsafe"
)

const (
	rlimitCPU    = 0
	rlimitFSIZE  = 1
	rlimitNOFILE = 7
	rlimitAS     = 9
)

type rlimit struct {
	Cur uint64
	Max uint64
}

func prlimit(pid int, resource int, limit uint64) error {
	value := rlimit{Cur: limit, Max: limit}
	_, _, errno := syscall.Syscall6(syscall.SYS_PRLIMIT64, uintptr(pid), uintptr(resource), uintptr(unsafe.Pointer(&value)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func applyProcessLimits(pid int, limits Limits) error {
	if limits.CPUSeconds > 0 {
		if err := prlimit(pid, rlimitCPU, limits.CPUSeconds); err != nil {
			return err
		}
	}
	if limits.MemoryBytes > 0 {
		if err := prlimit(pid, rlimitAS, limits.MemoryBytes); err != nil {
			return err
		}
	}
	if limits.FileBytes > 0 {
		if err := prlimit(pid, rlimitFSIZE, limits.FileBytes); err != nil {
			return err
		}
	}
	if limits.OpenFiles > 0 {
		if err := prlimit(pid, rlimitNOFILE, limits.OpenFiles); err != nil {
			return err
		}
	}
	return nil
}
