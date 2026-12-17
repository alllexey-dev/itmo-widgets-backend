package client

import (
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
)

const (
	// HeaderXClient is the header ClientHeader is read from.
	HeaderXClient = "X-Client"
	// MaxClientHeaderLength is the longest `X-Client` value that is read.
	MaxClientHeaderLength = 512
	// LocalSource is the `source` of a build made outside CI.
	LocalSource = "local"
)

var (
	officialChannels = []string{"github", "play", "appstore", "testflight", "sideload", "dev", "web"}
	officialSources  = []string{
		"alllexey-dev/itmo.widgets",
		"alllexey-dev/itmo-widgets-agent",
		"alllexey-dev/itmo-widgets-web",
		"alllexey-dev/itmo-mcp",
	}

	headerKeyPattern     = regexp.MustCompile(`^[a-z]+$`)
	headerValuePattern   = regexp.MustCompile(`^[A-Za-z0-9._/+-]{1,64}$`)
	headerChannelPattern = regexp.MustCompile(`^[a-z0-9-]{1,16}$`)
	agentUserAgent       = regexp.MustCompile(`^itmo-widgets-agent/([A-Za-z0-9._+-]{1,64})`)
)

// OfficialChannels lists the distribution channels of official builds.
func OfficialChannels() []string { return slices.Clone(officialChannels) }

// OfficialSources lists the repositories official builds are made from, in lower case.
func OfficialSources() []string { return slices.Clone(officialSources) }

// ClientHeader is what a client says about itself in `X-Client` (ITMO.Widgets ADR 0034): `key=value` pairs separated
// by `;`, e.g. `kind=android; version=2.3.0; build=20300; channel=play; os=36; install=<uuid>`. It names the build,
// never the user. A nil field is a key the client did not send.
type ClientHeader struct {
	Kind    ClientKind
	Version string
	Build   *string
	Channel *string
	Source  *string
	Commit  *string
	Base    *string
	OS      *string
	Browser *string
	Install *uuid.UUID
}

// Custom reports a fork or self-built client: a channel outside the official ones (the build identity says `custom`)
// or a building repository other than the official ones; `local` alone is no sign, the owner builds locally too.
// Admin views count it apart, under its upstream GroupVersion.
func (h ClientHeader) Custom() bool {
	if h.Channel != nil && !slices.Contains(officialChannels, *h.Channel) {
		return true
	}
	return h.Source != nil && *h.Source != LocalSource && !slices.Contains(officialSources, strings.ToLower(*h.Source))
}

// GroupVersion is the version a build counts under: an official build's own, a custom build's upstream base when it
// names one.
func (h ClientHeader) GroupVersion() string {
	if h.Custom() && h.Base != nil {
		return *h.Base
	}
	return h.Version
}

// ParseClientHeader reads the header, or returns nil when it is absent, too long or lacks a known `kind` or a
// `version`. Invalid pairs and unknown keys are skipped, the first of duplicate keys wins and an invalid `channel`
// or `install` is dropped.
func ParseClientHeader(header string) *ClientHeader {
	if len(header) > MaxClientHeaderLength {
		return nil
	}
	pairs := map[string]string{}
	for _, part := range strings.Split(header, ";") {
		key, value, found := strings.Cut(part, "=")
		if !found {
			continue
		}
		key, value = trim(key), trim(value)
		if !headerKeyPattern.MatchString(key) || !headerValuePattern.MatchString(value) {
			continue
		}
		if _, duplicate := pairs[key]; !duplicate {
			pairs[key] = value
		}
	}
	kind, ok := ClientKindFromWire(pairs["kind"])
	if !ok {
		return nil
	}
	version, ok := pairs["version"]
	if !ok {
		return nil
	}
	pair := func(key string) *string {
		if value, ok := pairs[key]; ok {
			return &value
		}
		return nil
	}
	h := &ClientHeader{
		Kind:    kind,
		Version: version,
		Build:   pair("build"),
		Channel: pair("channel"),
		Source:  pair("source"),
		Commit:  pair("commit"),
		Base:    pair("base"),
		OS:      pair("os"),
		Browser: pair("browser"),
	}
	if h.Channel != nil && !headerChannelPattern.MatchString(*h.Channel) {
		h.Channel = nil
	}
	if install, ok := pairs["install"]; ok {
		if id, ok := ParseUUID(install); ok {
			h.Install = &id
		}
	}
	return h
}

// ClientHeaderFromAgentUserAgent names an agent from before `X-Client`, which sends only its version in
// `User-Agent: itmo-widgets-agent/<version>`; nil for any other user agent.
func ClientHeaderFromAgentUserAgent(userAgent string) *ClientHeader {
	match := agentUserAgent.FindStringSubmatch(userAgent)
	if match == nil {
		return nil
	}
	return &ClientHeader{Kind: ClientKindAgent, Version: match[1]}
}

// trim drops the leading and trailing ASCII whitespace (space, tab, CR, LF, VT, FF) around a key or a value.
func trim(s string) string {
	return strings.Trim(s, " \t\r\n\v\f")
}

// ParseUUID reads a UUID in the canonical form only: 36 characters, hexadecimal groups of 8-4-4-4-12 separated by
// dashes, in any case. Anything else (no dashes, braces, a urn: prefix, shorter groups) is no UUID.
func ParseUUID(s string) (uuid.UUID, bool) {
	if len(s) != 36 {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, false
	}
	return id, true
}
