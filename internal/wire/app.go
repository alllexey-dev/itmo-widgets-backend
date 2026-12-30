package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"

// AppPlatform is the client platform whose version metadata is read or set; values are case-sensitive on the wire
// (the `platform` query parameter of `GET /api/app/version-info`, RegisterDeviceRequest.platform). The type lives
// in platform/client, next to the X-Client header it is derived from.
type AppPlatform = client.AppPlatform

const (
	AppPlatformAndroid = client.AppPlatformAndroid
	AppPlatformIOS     = client.AppPlatformIOS
)

// AppVersionInfo is app release metadata. Note is plain text, not HTML or Markdown; it may be empty.
type AppVersionInfo struct {
	MinVersion    string `json:"minVersion"`
	LatestVersion string `json:"latestVersion"`
	Note          string `json:"note"`
}

// AppStats is the public figures of ITMO.Widgets. Users is the accounts now, deleted ones excluded.
type AppStats struct {
	Users int64 `json:"users"`
}
