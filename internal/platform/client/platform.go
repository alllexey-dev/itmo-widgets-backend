package client

// AppPlatform is the client platform whose version metadata is read or set; values are case-sensitive on the wire.
type AppPlatform string

const (
	AppPlatformAndroid AppPlatform = "ANDROID"
	AppPlatformIos     AppPlatform = "IOS"
)

func (AppPlatform) EnumValues() []string { return []string{"ANDROID", "IOS"} }
