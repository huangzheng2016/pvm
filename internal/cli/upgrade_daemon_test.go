package cli

import "testing"

func TestPrepareDaemonForRuntimeChange(t *testing.T) {
	stops := 0
	stop := func() int { stops++; return 0 }
	for _, tc := range []struct {
		name                     string
		goos                     string
		daemonRunning, noRestart bool
		wantStop                 bool
	}{
		{name: "unix keeps existing order", goos: "linux", daemonRunning: true},
		{name: "windows stops before replacement", goos: "windows", daemonRunning: true, wantStop: true},
		{name: "windows no restart", goos: "windows", daemonRunning: true, noRestart: true},
		{name: "daemon already stopped", goos: "windows"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stops = 0
			if err := prepareDaemonForRuntimeChange(tc.goos, tc.daemonRunning, tc.noRestart, stop); err != nil {
				t.Fatal(err)
			}
			if (stops != 0) != tc.wantStop {
				t.Fatalf("stop calls = %d, wantStop = %v", stops, tc.wantStop)
			}
		})
	}
}
