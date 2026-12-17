package wire

// RegisterDeviceRequest is the body of `POST /api/device/register-device`. `fcmToken` is the field name released
// clients send; they send nothing else, so an absent Platform means ANDROID, an absent AlertsAllowed means true.
// AppVersion is the app's version name, at most 32 characters.
type RegisterDeviceRequest struct {
	FCMToken      string       `json:"fcmToken" jsonx:"required"`
	DeviceName    string       `json:"deviceName" jsonx:"required"`
	Platform      *AppPlatform `json:"platform"`
	AlertsAllowed *bool        `json:"alertsAllowed"`
	AppVersion    *string      `json:"appVersion"`
}

// UnregisterDeviceRequest is the body of `DELETE /api/device/current`: the FCM registration to detach from the
// authenticated user during logout.
type UnregisterDeviceRequest struct {
	FCMToken string `json:"fcmToken" jsonx:"required"`
}
