package main

import (
	"testing"
	"time"
)

func TestKeepaliveConfig(t *testing.T) {
	for raw, want := range map[string]time.Duration{"": 6 * time.Hour, "0": 0, "1m": time.Minute, "2h": 2 * time.Hour} {
		got, e := parseKeepaliveInterval(raw)
		if e != nil || got != want {
			t.Fatalf("%q: %s %v", raw, got, e)
		}
	}
	for _, raw := range []string{"-1h", "1s", "bad"} {
		if _, e := parseKeepaliveInterval(raw); e == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}
