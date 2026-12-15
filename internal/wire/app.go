package wire

// AppPlatform is the client platform whose version metadata is read or set; values are case-sensitive on the wire
// (the `platform` query parameter of `GET /api/app/version-info`, RegisterDeviceRequest.platform).
type AppPlatform string

const (
	AppPlatformAndroid AppPlatform = "ANDROID"
	AppPlatformIOS     AppPlatform = "IOS"
)

func (AppPlatform) EnumValues() []string { return []string{"ANDROID", "IOS"} }

// AppVersionInfo is app release metadata. Note is plain text, not HTML or Markdown; it may be empty.
type AppVersionInfo struct {
	MinVersion    string `json:"minVersion"`
	LatestVersion string `json:"latestVersion"`
	Note          string `json:"note"`
}
