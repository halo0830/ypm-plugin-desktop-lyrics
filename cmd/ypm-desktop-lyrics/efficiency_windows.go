//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	processPowerThrottling               = 4
	processPowerThrottlingCurrentVersion = 1
	processPowerThrottlingExecutionSpeed = 0x1
)

type processPowerThrottlingState struct {
	Version     uint32
	ControlMask uint32
	StateMask   uint32
}

var (
	procSetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetProcessInformation")
	procGetProcessInformation = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessInformation")
)

// efficiencyModeEnabled reports whether the helper should request Windows 11
// efficiency mode. It defaults to on; YPM_EFFICIENCY_MODE=0 (or false/off/no)
// opts out for troubleshooting or when full-speed scheduling is preferred.
func efficiencyModeEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("YPM_EFFICIENCY_MODE"))) {
	case "0", "false", "off", "no":
		return false
	default:
		return true
	}
}

// enableEfficiencyMode puts this process in Windows 11's efficiency mode. That
// is both a lower base priority (Idle, called "Low" in Task Manager) and
// EcoQoS execution-speed throttling, so foreground work runs first and this
// process favors efficiency cores and lower clocks when the CPU is contended.
// Setting both the control and state bits makes the throttle policy ours
// instead of Windows' focus/visibility heuristic. Task Manager only shows its
// efficiency-mode leaf once both parts are active.
func enableEfficiencyMode() error {
	state := processPowerThrottlingState{
		Version:     processPowerThrottlingCurrentVersion,
		ControlMask: processPowerThrottlingExecutionSpeed,
		StateMask:   processPowerThrottlingExecutionSpeed,
	}
	r1, _, callErr := procSetProcessInformation.Call(
		uintptr(windows.CurrentProcess()),
		processPowerThrottling,
		uintptr(unsafe.Pointer(&state)),
		unsafe.Sizeof(state),
	)
	if r1 == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno != 0 {
			return fmt.Errorf("SetProcessInformation: %w", errno)
		}
		return errors.New("SetProcessInformation failed without a Windows error")
	}
	// EcoQoS alone is not enough for Task Manager to treat the process as in
	// efficiency mode; its base priority must be Idle (Low) as well.
	if err := windows.SetPriorityClass(windows.CurrentProcess(), windows.IDLE_PRIORITY_CLASS); err != nil {
		return fmt.Errorf("SetPriorityClass(IDLE): %w", err)
	}
	return nil
}

// efficiencyModeActive reads back the process power throttling policy and
// reports whether execution-speed throttling is ours to control and enabled.
func efficiencyModeActive() (bool, error) {
	state := processPowerThrottlingState{Version: processPowerThrottlingCurrentVersion}
	r1, _, callErr := procGetProcessInformation.Call(
		uintptr(windows.CurrentProcess()),
		processPowerThrottling,
		uintptr(unsafe.Pointer(&state)),
		unsafe.Sizeof(state),
	)
	if r1 == 0 {
		if errno, ok := callErr.(syscall.Errno); ok && errno != 0 {
			return false, fmt.Errorf("GetProcessInformation: %w", errno)
		}
		return false, errors.New("GetProcessInformation failed without a Windows error")
	}
	return state.ControlMask&processPowerThrottlingExecutionSpeed != 0 &&
		state.StateMask&processPowerThrottlingExecutionSpeed != 0, nil
}

// requestEfficiencyMode applies the default-on policy.
func requestEfficiencyMode() error {
	if !efficiencyModeEnabled() {
		return nil
	}
	return enableEfficiencyMode()
}
