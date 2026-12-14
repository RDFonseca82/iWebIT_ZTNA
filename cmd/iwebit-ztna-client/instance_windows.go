//go:build windows

package main

import (
	"errors"
	"fmt"
	"log"

	"golang.org/x/sys/windows"
)

const (
	instanceMutexName = `Local\iWebIT.ZTNA.Client`
	openEventName     = `Local\iWebIT.ZTNA.Client.Open`
)

// acquireSingleInstance prevents duplicate tray icons after an MSI launch,
// Start Menu launch or the per-user Startup shortcut. Local scope allows one
// independent interactive session on a terminal server.
func acquireSingleInstance() (bool, func(), <-chan struct{}, error) {
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(instanceMutexName))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return false, func() {}, nil, fmt.Errorf("create mutex: %w", err)
	}
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if handle != 0 {
			_ = windows.CloseHandle(handle)
		}
		// A second Start Menu/Desktop launch is an instruction to bring the
		// already-running agent to the foreground, not a reason to do nothing.
		event, openErr := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windows.StringToUTF16Ptr(openEventName))
		if openErr == nil {
			_ = windows.SetEvent(event)
			_ = windows.CloseHandle(event)
		}
		return false, func() {}, nil, nil
	}

	event, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(openEventName))
	if err != nil {
		_ = windows.CloseHandle(handle)
		return false, func() {}, nil, fmt.Errorf("create open event: %w", err)
	}
	openRequests := make(chan struct{}, 1)
	go func() {
		for {
			result, waitErr := windows.WaitForSingleObject(event, windows.INFINITE)
			if waitErr != nil || result != windows.WAIT_OBJECT_0 {
				if waitErr != nil {
					log.Printf("ZTNA open event stopped: %v", waitErr)
				}
				return
			}
			select {
			case openRequests <- struct{}{}:
			default:
			}
		}
	}()
	return true, func() {
		_ = windows.CloseHandle(event)
		_ = windows.CloseHandle(handle)
	}, openRequests, nil
}
