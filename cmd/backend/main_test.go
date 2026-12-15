package main

import "testing"

// A missing required variable stops the start with exit code 1, before any connection is made.
func TestInvalidConfigurationExitsOne(t *testing.T) {
	t.Setenv("DB_URL", "")
	t.Setenv("DB_USER", "")
	t.Setenv("DB_PASSWORD", "")
	if code := run(); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
}
