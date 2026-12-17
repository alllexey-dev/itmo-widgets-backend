package module

import "testing"

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"users": true, "sport_automation": true, "isu_verification": true, "a1": true,
		"": false, "Users": false, "1users": false, "_users": false, "sport-queue": false, "sport queue": false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}
