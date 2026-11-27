package app

import "testing"

func TestPhase(t *testing.T) {
	cases := []struct{ desired, runtime, want string }{
		{statusRunning, statusRunning, "running"},
		{statusRunning, statusStopped, "starting"},
		{statusRunning, statusCreating, "installing"},
		{statusStopped, statusRunning, "stopping"},
		{statusStopped, statusStopped, "stopped"},
		{statusStopped, statusFailed, "failed"},
		{statusRunning, "n/a", "unknown"},
		{statusRunning, "", "unknown"},
		{"", statusRunning, "unknown"},
	}
	for _, c := range cases {
		if got := Phase(c.desired, c.runtime); got != c.want {
			t.Errorf("Phase(%q, %q) = %q, want %q", c.desired, c.runtime, got, c.want)
		}
	}
}
