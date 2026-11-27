package main

import "testing"

func TestToneOfAppPhases(t *testing.T) {
	for state, want := range map[string]tone{
		"running": toneOK, "installing": toneBusy, "starting": toneBusy, "stopping": toneBusy,
		"stopped": toneNeutral, "failed": toneBad, "unknown": toneWarn,
	} {
		if got := toneOf(state); got != want {
			t.Errorf("toneOf(%q) = %v, want %v", state, got, want)
		}
	}
}
