package client

import (
	"regexp"
	"strconv"
)

const (
	// HeaderXAppVersion is the header ClientVersion is read from.
	HeaderXAppVersion = "X-App-Version"
	// MaxClientVersionHeaderLength is the longest `X-App-Version` value that is read.
	MaxClientVersionHeaderLength = 100
	// MaxClientVersionLength is the longest version name that is kept.
	MaxClientVersionLength = 32
)

var clientVersionFormat = regexp.MustCompile(
	`^([0-9]{1,4}(?:\.[0-9]{1,4}){1,3}(?:-[0-9A-Za-z.]{1,16})?) \(([1-9][0-9]{0,8})\); (android|ios); ([a-z][a-z0-9-]{0,15})$`,
)

// ClientVersion is the app build a request came from, as the `X-App-Version` header names it:
// `<versionName> (<versionCode>); <platform>; <distribution>`, for example `2.3.0-beta.1 (20291); android; github`.
// Android 2.2 and older send no header.
type ClientVersion struct {
	Version      string
	Build        int
	Platform     AppPlatform
	Distribution string
}

// ParseClientVersion reads the header's value, or returns nil when it is absent, longer than
// MaxClientVersionHeaderLength or not in the format.
func ParseClientVersion(header string) *ClientVersion {
	if len(header) > MaxClientVersionHeaderLength {
		return nil
	}
	match := clientVersionFormat.FindStringSubmatch(header)
	if match == nil {
		return nil
	}
	version := match[1]
	if len(version) > MaxClientVersionLength {
		return nil
	}
	build, err := strconv.Atoi(match[2])
	if err != nil {
		return nil
	}
	platform := AppPlatformAndroid
	if match[3] == "ios" {
		platform = AppPlatformIOS
	}
	return &ClientVersion{Version: version, Build: build, Platform: platform, Distribution: match[4]}
}
