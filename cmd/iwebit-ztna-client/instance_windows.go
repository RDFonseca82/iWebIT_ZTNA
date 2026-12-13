//go:build windows

package main

import (
	"errors"
	"fmt"

	"golang.org/x/sys/windows"
)

// acquireSingleInstance prevents duplicate tray icons after an MSI launch,
// Start Menu launch or the per-user Startup shortcut. Local scope allows one
// independent interactive session on a terminal server.
func acquireSingleInstance() (bool, func(), error) {
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\iWebIT.ZTNA.Client`))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return false, func() {}, fmt.Errorf("create mutex: %w", err)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		return false, func() {}, nil
	}
	return true, func() { _ = windows.CloseHandle(handle) }, nil
}
