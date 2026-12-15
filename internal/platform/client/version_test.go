package client

import (
	"strings"
	"testing"
)

func TestParseClientVersion(t *testing.T) {
	accepted := []struct {
		header string
		want   ClientVersion
	}{
		{"2.3.0-beta.1 (20291); android; github", ClientVersion{"2.3.0-beta.1", 20291, AppPlatformAndroid, "github"}},
		{"2.3.0 (20300); android; play", ClientVersion{"2.3.0", 20300, AppPlatformAndroid, "play"}},
		{"2.3 (1); ios; appstore", ClientVersion{"2.3", 1, AppPlatformIos, "appstore"}},
		{"2.3.1.4 (999999999); ios; testflight", ClientVersion{"2.3.1.4", 999_999_999, AppPlatformIos, "testflight"}},
	}
	for _, c := range accepted {
		got := ParseClientVersion(c.header)
		if got == nil || *got != c.want {
			t.Errorf("ParseClientVersion(%q) = %+v, want %+v", c.header, got, c.want)
		}
	}

	ignored := []string{
		"",
		"okhttp/4.12.0",
		"2.3.0-beta.1",
		"2.3.0 (20291)",
		"2.3.0 (20291); android",
		"2.3.0 (20291); windows; github",
		"2.3.0 (20291); Android; github",
		"2.3.0 (20291); android; GitHub",
		"2.3.0 (20291); android; github; extra",
		"2.3.0 (20291);android;github",
		" 2.3.0 (20291); android; github",
		"2.3.0 (20291); android; github ",
		"2.3.0 (0); android; github",
		"2.3.0 (020291); android; github",
		"2.3.0 (1234567890); android; github",
		"2 (20291); android; github",
		"v2.3.0 (20291); android; github",
		"2.3.0- (20291); android; github",
		"2.3.0-beta 1 (20291); android; github",
		"2.3.0 (20291); android; -github",
		"2.3.0 (20291); android; github\n",
		"2.3.0 (20291); android; " + strings.Repeat("d", 17),
		// Beyond the Kotlin list: the other bounds of the format.
		"2.3.0.1.2 (20291); android; github",
		"12345.3.0 (20291); android; github",
		"2.3.0-" + strings.Repeat("a", 17) + " (20291); android; github",
		"2.3.0-beta_1 (20291); android; github",
		"2.3.0 (20291); android; 1github",
		"2.3.0  (20291); android; github",
		"\u0662.3.0 (20291); android; github",
	}
	for _, header := range ignored {
		if got := ParseClientVersion(header); got != nil {
			t.Errorf("accepted: %q as %+v", header, *got)
		}
	}
}

func TestParseClientVersionOversized(t *testing.T) {
	// A version name longer than its column.
	longest := "1234.1234.1234.1234-" + strings.Repeat("a", 13) + " (123456789); android; " + strings.Repeat("d", 16)
	if got := ParseClientVersion(longest); got != nil {
		t.Errorf("accepted a version name of %d characters", len(got.Version))
	}
	fits := "1234.1234.1234-" + strings.Repeat("a", 16) + " (123456789); android; " + strings.Repeat("d", 16)
	if got := ParseClientVersion(fits); got == nil || len(got.Version) != 31 {
		t.Errorf("ParseClientVersion(%q) = %+v, want a version name of 31 characters", fits, got)
	}
	if got := ParseClientVersion(fits + strings.Repeat(" ", MaxClientVersionHeaderLength)); got != nil {
		t.Errorf("accepted trailing spaces: %+v", *got)
	}
	header := "2.3.0 (20291); android; github"
	padded := header + strings.Repeat("x", MaxClientVersionHeaderLength+1-len(header))
	if got := ParseClientVersion(padded); got != nil {
		t.Errorf("accepted a header of %d characters: %+v", len(padded), *got)
	}
}

func TestAppPlatform(t *testing.T) {
	values := AppPlatform("").EnumValues()
	if len(values) != 2 || values[0] != string(AppPlatformAndroid) || values[1] != string(AppPlatformIos) {
		t.Errorf("EnumValues() = %v", values)
	}
	if AppPlatformAndroid != "ANDROID" || AppPlatformIos != "IOS" {
		t.Errorf("wire values: %q, %q", AppPlatformAndroid, AppPlatformIos)
	}
}
