//go:build !windows

package main

// requestEfficiencyMode is a no-op outside Windows.
func requestEfficiencyMode() error { return nil }
