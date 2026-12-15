package client

// ClientKind is what kind of client a client instance is; `kind` in `X-Client` is the lowercase name.
type ClientKind string

const (
	ClientKindAndroid ClientKind = "ANDROID"
	ClientKindIos     ClientKind = "IOS"
	ClientKindWeb     ClientKind = "WEB"
	ClientKindAgent   ClientKind = "AGENT"
	ClientKindMcp     ClientKind = "MCP"
)

func (ClientKind) EnumValues() []string { return []string{"ANDROID", "IOS", "WEB", "AGENT", "MCP"} }

// IsApp reports an app install, keyed by its own install id; the other kinds are connections, keyed by the
// connection id.
func (k ClientKind) IsApp() bool { return k == ClientKindAndroid || k == ClientKindIos }

// AppClientKinds lists the kinds that are app installs.
func AppClientKinds() []ClientKind { return []ClientKind{ClientKindAndroid, ClientKindIos} }

// ClientKindFromWire reads the `kind` of `X-Client`: the lowercase name, case-sensitively.
func ClientKindFromWire(value string) (ClientKind, bool) {
	switch value {
	case "android":
		return ClientKindAndroid, true
	case "ios":
		return ClientKindIos, true
	case "web":
		return ClientKindWeb, true
	case "agent":
		return ClientKindAgent, true
	case "mcp":
		return ClientKindMcp, true
	}
	return "", false
}
