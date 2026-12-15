package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"

// AppPlatform belongs to the Kotlin feature `app` (feature/app/model/AppPlatform.kt); InstallInfo of the connections
// feature embeds it. The type itself lives in internal/platform/client, which the X-App-Version parser needs. Drop
// this declaration when the wire file of the app feature declares the same alias.
type AppPlatform = client.AppPlatform
