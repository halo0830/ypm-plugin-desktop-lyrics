//go:build windows

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestEfficiencyModeDefaultOnWithOptOut(t *testing.T) {
	for _, v := range []string{"", "1", "true", "on", "TRUE"} {
		t.Setenv("YPM_EFFICIENCY_MODE", v)
		if !efficiencyModeEnabled() {
			t.Fatalf("YPM_EFFICIENCY_MODE=%q should keep efficiency mode enabled", v)
		}
	}
	for _, v := range []string{"0", "false", "off", "no", " Off "} {
		t.Setenv("YPM_EFFICIENCY_MODE", v)
		if efficiencyModeEnabled() {
			t.Fatalf("YPM_EFFICIENCY_MODE=%q should opt out", v)
		}
	}
}

func TestRequestEfficiencyModeSetsExecutionSpeedThrottle(t *testing.T) {
	t.Cleanup(func() {
		_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.NORMAL_PRIORITY_CLASS)
	})
	t.Setenv("YPM_EFFICIENCY_MODE", "")
	if err := requestEfficiencyMode(); err != nil {
		t.Fatalf("requestEfficiencyMode: %v", err)
	}
	on, err := efficiencyModeActive()
	if err != nil {
		t.Fatalf("efficiencyModeActive: %v", err)
	}
	if !on {
		t.Fatal("execution-speed power throttling is not active after requestEfficiencyMode")
	}
	class, err := windows.GetPriorityClass(windows.CurrentProcess())
	if err != nil {
		t.Fatalf("GetPriorityClass: %v", err)
	}
	if class != windows.IDLE_PRIORITY_CLASS {
		t.Fatalf("priority class = 0x%x, want IDLE_PRIORITY_CLASS (0x%x) for Task Manager efficiency mode", class, windows.IDLE_PRIORITY_CLASS)
	}
}
