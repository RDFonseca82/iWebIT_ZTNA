//go:build windows

package activity

import (
	"time"

	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	getLastInputInfo = user32.NewProc("GetLastInputInfo")
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	getTickCount64   = kernel32.NewProc("GetTickCount64")
)

type lastInputInfo struct {
	cbSize uint32
	dwTime uint32
}

func IdleDuration() time.Duration {
	info := lastInputInfo{cbSize: uint32(unsafeSizeofLastInputInfo())}
	if _, _, err := getLastInputInfo.Call(uintptr(unsafePointer(&info))); err != windows.ERROR_SUCCESS {
		return 0
	}
	tick, _, _ := getTickCount64.Call()
	now := uint64(tick)
	last := uint64(info.dwTime)
	// GetLastInputInfo is a DWORD; use the low 32 bits to handle wraparound.
	idleMilliseconds := uint32(now) - uint32(last)
	return time.Duration(idleMilliseconds) * time.Millisecond
}
