package client

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func ptr(s string) *string { return &s }

func TestParseClientHeader(t *testing.T) {
	install := uuid.MustParse("3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b")
	ios := func(version string) *ClientHeader { return &ClientHeader{Kind: ClientKindIos, Version: version} }
	const short = "kind=ios; version=1;"
	cases := []struct {
		name   string
		header string
		want   *ClientHeader
	}{
		{
			"every key of an app header",
			"kind=android; version=2.3.0; build=20300; channel=play; source=alllexey-dev/ITMO.Widgets; commit=abc1234; " +
				"os=36; install=" + install.String(),
			&ClientHeader{
				Kind: ClientKindAndroid, Version: "2.3.0", Build: ptr("20300"), Channel: ptr("play"),
				Source: ptr("alllexey-dev/ITMO.Widgets"), Commit: ptr("abc1234"), OS: ptr("36"), Install: &install,
			},
		},
		{
			"invalid pairs and unknown keys are skipped, the first of duplicates is kept",
			"kind=web;version=abc123;browser=chrome/131;browser=firefox/1;x=y;bad;note=a b;channel=Web!",
			&ClientHeader{Kind: ClientKindWeb, Version: "abc123", Browser: ptr("chrome/131")},
		},
		{"an install that is no UUID is dropped", "kind=ios; version=2.3.0; install=not-a-uuid", ios("2.3.0")},
		{"absent", "", nil},
		{"no kind", "version=2.3.0", nil},
		{"no version", "kind=android", nil},
		{"an unknown kind", "kind=desktop; version=1", nil},
		{"a kind in upper case", "kind=ANDROID; version=1", nil},
		{"too long", "kind=android; version=1; " + strings.Repeat("os=1; ", 100), nil},

		{"the kind agent", "kind=agent;version=1", &ClientHeader{Kind: ClientKindAgent, Version: "1"}},
		{"the kind mcp", "kind=mcp;version=1", &ClientHeader{Kind: ClientKindMcp, Version: "1"}},
		{"a base", "kind=mcp; version=0.5.0-fork; base=0.5.0", &ClientHeader{Kind: ClientKindMcp, Version: "0.5.0-fork", Base: ptr("0.5.0")}},
		{"the first kind wins even when a later one is known", "kind=desktop; kind=ios; version=1", nil},
		{"an invalid first pair does not take the key", "kind=a b; kind=ios; version=1", ios("1")},
		{"a channel out of its format is dropped", "kind=ios; version=1; channel=App.Store", ios("1")},
		{"a channel longer than 16 is dropped", "kind=ios; version=1; channel=" + strings.Repeat("c", 17), ios("1")},
		{"a dropped channel still takes the key", "kind=ios; version=1; channel=App.Store; channel=appstore", ios("1")},
		{"a value is everything after the first =", "kind=ios; version=1; build=a=b", ios("1")},
		{"a key in upper case is no key", "Kind=web; kind=ios; version=1", ios("1")},
		{"an empty value is no pair", "kind=ios; version=; version=2", ios("2")},
		{"a value of 64 characters", "kind=ios; version=" + strings.Repeat("1", 64), ios(strings.Repeat("1", 64))},
		{"a value of 65 characters", "kind=ios; version=" + strings.Repeat("1", 65), nil},
		{"tabs and spaces around keys and values", "\tkind = ios ;\t version\t=\t1 ", ios("1")},
		{"CR, LF, VT and FF are trimmed", "\r\nkind=ios\v;\fversion=1\r\n", ios("1")},
		{"a no-break space byte is no whitespace", "kind=ios\xa0; version=1", nil},
		{"a no-break space in UTF-8 is no whitespace", "kind=ios\u00a0; version=1", nil},
		{"a separator control byte is no whitespace", "kind=ios\x1f; version=1", nil},
		{"a next-line byte is no whitespace", "kind=ios\x85; version=1", nil},
		{"exactly the longest header", short + strings.Repeat(" ", MaxClientHeaderLength-len(short)), ios("1")},
		{"one over the longest header", short + strings.Repeat(" ", MaxClientHeaderLength+1-len(short)), nil},
	}
	for _, c := range cases {
		got := ParseClientHeader(c.header)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ParseClientHeader(%q) = %s, want %s", c.name, c.header, show(got), show(c.want))
		}
	}

	app := ParseClientHeader(cases[0].header)
	if app.Custom() {
		t.Error("an official app build is custom")
	}
	if got := app.GroupVersion(); got != "2.3.0" {
		t.Errorf("GroupVersion() = %q", got)
	}
}

// `install` is a UUID in the canonical 8-4-4-4-12 form, in any case; nothing else is.
func TestParseClientHeaderInstall(t *testing.T) {
	cases := []struct {
		install string
		want    string // empty: dropped
	}{
		{"3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b", "3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b"},
		{"3F2B8C1E-5D47-4A90-B6E1-0C9D8E7F6A5B", "3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b"},
		{"00000000-0000-0000-0000-000000000000", "00000000-0000-0000-0000-000000000000"},
		{"1-2-3-4-5", ""},
		{"+1-+2-+3-+4-+5", ""},
		{"3f2b8c1e5d474a90b6e10c9d8e7f6a5b", ""},
		{"{3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b}", ""},
		{"urn:uuid:3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b", ""},
		{"3f2b8c1e-5d47-4a90-b6e1-0c9d8e7f6a5b0", ""},
		{"3f2b8c1-e5d47-4a90-b6e1-0c9d8e7f6a5b", ""},
		{"3f2b8c1e-5d47-4a90-b6e1", ""},
		{"3f2b8c1g-5d47-4a90-b6e1-0c9d8e7f6a5b", ""},
		{"not-a-uuid", ""},
	}
	for _, c := range cases {
		h := ParseClientHeader("kind=android; version=1; install=" + c.install)
		if h == nil {
			t.Errorf("install=%s: the header is ignored", c.install)
			continue
		}
		got := ""
		if h.Install != nil {
			got = h.Install.String()
		}
		if got != c.want {
			t.Errorf("install=%s: read as %q, want %q", c.install, got, c.want)
		}
		id, ok := ParseUUID(c.install)
		if ok != (c.want != "") || (ok && id.String() != c.want) {
			t.Errorf("ParseUUID(%q) = %s, %t", c.install, id, ok)
		}
	}
}

func TestClientHeaderCustom(t *testing.T) {
	cases := []struct {
		name         string
		header       ClientHeader
		custom       bool
		groupVersion string
	}{
		{
			"a fork counts under its upstream version",
			ClientHeader{Kind: ClientKindIos, Version: "2.3.0-fork", Channel: ptr("custom"), Source: ptr("someone/ITMO.Widgets"), Base: ptr("2.3.0")},
			true, "2.3.0",
		},
		{
			"an official channel built from another repository",
			ClientHeader{Kind: ClientKindAndroid, Version: "2.3.0", Channel: ptr("github"), Source: ptr("someone/ITMO.Widgets")},
			true, "2.3.0",
		},
		{
			"a custom channel built locally",
			ClientHeader{Kind: ClientKindAgent, Version: "1.4.0", Channel: ptr("custom"), Source: ptr("local")},
			true, "1.4.0",
		},
		{
			"a custom build without a base counts under its own version",
			ClientHeader{Kind: ClientKindAndroid, Version: "2.3.1", Channel: ptr("custom")},
			true, "2.3.1",
		},
		{
			"an official agent",
			ClientHeader{Kind: ClientKindAgent, Version: "1.4.0", Channel: ptr("github"), Source: ptr("alllexey-dev/itmo-widgets-agent")},
			false, "1.4.0",
		},
		{"no channel and no source", ClientHeader{Kind: ClientKindAndroid, Version: "2.3.0"}, false, "2.3.0"},
		{
			// The owner's official build made on a laptop.
			"an official channel built locally",
			ClientHeader{Kind: ClientKindIos, Version: "2.3.0", Channel: ptr("appstore"), Source: ptr("local")},
			false, "2.3.0",
		},
		{
			"the official repository in its own case",
			ClientHeader{Kind: ClientKindAndroid, Version: "2.3.0", Channel: ptr("play"), Source: ptr("alllexey-dev/ITMO.Widgets")},
			false, "2.3.0",
		},
		{
			"an official build ignores a base",
			ClientHeader{Kind: ClientKindAndroid, Version: "2.3.1", Channel: ptr("play"), Base: ptr("2.3.0")},
			false, "2.3.1",
		},
		{"local in upper case is another source", ClientHeader{Kind: ClientKindAndroid, Version: "1", Source: ptr("LOCAL")}, true, "1"},
		{"an empty channel is not official", ClientHeader{Kind: ClientKindAndroid, Version: "1", Channel: ptr("")}, true, "1"},
	}
	for _, c := range cases {
		if got := c.header.Custom(); got != c.custom {
			t.Errorf("%s: Custom() = %t", c.name, got)
		}
		if got := c.header.GroupVersion(); got != c.groupVersion {
			t.Errorf("%s: GroupVersion() = %q, want %q", c.name, got, c.groupVersion)
		}
	}
	for _, channel := range OfficialChannels() {
		if (ClientHeader{Kind: ClientKindWeb, Version: "1", Channel: &channel}).Custom() {
			t.Errorf("the official channel %s is custom", channel)
		}
	}
	for _, source := range OfficialSources() {
		if (ClientHeader{Kind: ClientKindWeb, Version: "1", Source: &source}).Custom() {
			t.Errorf("the official source %s is custom", source)
		}
	}
}

func TestClientHeaderFromAgentUserAgent(t *testing.T) {
	agent := func(version string) *ClientHeader { return &ClientHeader{Kind: ClientKindAgent, Version: version} }
	cases := []struct {
		userAgent string
		want      *ClientHeader
	}{
		{"itmo-widgets-agent/1.2.0", agent("1.2.0")},
		{"Mozilla/5.0", nil},
		{"", nil},
		{"itmo-widgets-agent/1.2.0 (linux; arm64)", agent("1.2.0")},
		{"itmo-widgets-agent/1.2.0-rc.1+build_7/x", agent("1.2.0-rc.1+build_7")},
		{"itmo-widgets-agent/" + strings.Repeat("1", 70), agent(strings.Repeat("1", 64))},
		{"itmo-widgets-agent/", nil},
		{"itmo-widgets-agent", nil},
		{" itmo-widgets-agent/1.2.0", nil},
		{"curl/8 itmo-widgets-agent/1.2.0", nil},
		{"curl/8\nitmo-widgets-agent/1.2.0", nil},
		{"ITMO-Widgets-Agent/1.2.0", nil},
	}
	for _, c := range cases {
		if got := ClientHeaderFromAgentUserAgent(c.userAgent); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ClientHeaderFromAgentUserAgent(%q) = %s, want %s", c.userAgent, show(got), show(c.want))
		}
	}
}

func TestClientKind(t *testing.T) {
	wire := map[string]ClientKind{
		"android": ClientKindAndroid, "ios": ClientKindIos, "web": ClientKindWeb, "agent": ClientKindAgent, "mcp": ClientKindMcp,
	}
	for value, want := range wire {
		if got, ok := ClientKindFromWire(value); !ok || got != want {
			t.Errorf("ClientKindFromWire(%q) = %q, %t", value, got, ok)
		}
		if lower := strings.ToLower(string(want)); lower != value {
			t.Errorf("%s: the wire value is not the lowercase name", want)
		}
	}
	for _, value := range []string{"", "ANDROID", "Android", "app", "desktop", " ios"} {
		if got, ok := ClientKindFromWire(value); ok {
			t.Errorf("ClientKindFromWire(%q) = %q", value, got)
		}
	}
	names := ClientKind("").EnumValues()
	if len(names) != len(wire) {
		t.Errorf("EnumValues() = %v", names)
	}
	for _, name := range names {
		kind := ClientKind(name)
		if want := name == "ANDROID" || name == "IOS"; kind.IsApp() != want {
			t.Errorf("%s: IsApp() = %t", kind, kind.IsApp())
		}
	}
	if got := AppClientKinds(); !reflect.DeepEqual(got, []ClientKind{ClientKindAndroid, ClientKindIos}) {
		t.Errorf("AppClientKinds() = %v", got)
	}
}

func show(h *ClientHeader) string {
	if h == nil {
		return "nil"
	}
	var b strings.Builder
	b.WriteString("{" + string(h.Kind) + " " + h.Version)
	for _, f := range []struct {
		name  string
		value *string
	}{
		{"build", h.Build}, {"channel", h.Channel}, {"source", h.Source}, {"commit", h.Commit}, {"base", h.Base},
		{"os", h.OS}, {"browser", h.Browser},
	} {
		if f.value != nil {
			b.WriteString(" " + f.name + "=" + *f.value)
		}
	}
	if h.Install != nil {
		b.WriteString(" install=" + h.Install.String())
	}
	return b.String() + "}"
}
