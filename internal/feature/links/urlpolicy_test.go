package links

import (
	"strings"
	"testing"
)

func mustNormalize(t *testing.T, raw string) Resource {
	t.Helper()
	r, err := Normalize(raw)
	if err != nil {
		t.Fatalf("%q: %v", raw, err)
	}
	return r
}

func TestAnyHTTPSHostIsAccepted(t *testing.T) {
	for _, host := range []string{"docs.google.com", "github.com", "evil.example", "vk.com", "t.me", "my.itmo.ru", "127.0.0.1",
		"team.notion.site"} {
		if got := mustNormalize(t, "https://"+host+"/path").URL; got != "https://"+host+"/path" {
			t.Fatalf("%s: %s", host, got)
		}
	}
}

func TestInternationalizedHostsAreConvertedToPunycode(t *testing.T) {
	if got := mustNormalize(t, "https://пример.рф/путь").URL; got != "https://xn--e1afmkfd.xn--p1ai/%D0%BF%D1%83%D1%82%D1%8C" {
		t.Fatal(got)
	}
}

func TestPlainHTTPCredentialsAlternatePortsAndMalformedInputAreRejected(t *testing.T) {
	for _, raw := range []string{
		"http://github.com/x", "https://user@github.com/x", "https://user:secret@example.org/x",
		"https://github.com:8443/x", "https://example.org:80/x", "file:///tmp/a", "//github.com/x", "javascript:alert(1)",
		"mailto:someone@example.org", "https://github.com/" + strings.Repeat("x", 2000), "https://github.com/with space", "", "   ",
		"https://exa_mple.org/x", "https://github.com/a%zz", "https://github.com/a#b#c", "https://github.com/<x>",
		"https://%67ithub.com/x", "https:///x",
	} {
		if _, err := Normalize(raw); err == nil || !strings.Contains(err.Error(), "invalid_request_data") {
			t.Fatalf("%q: %v", raw, err)
		}
	}
	if got := mustNormalize(t, "https://github.com:443/x").URL; got != "https://github.com/x" {
		t.Fatal(got)
	}
}

func TestSheetGidIsPreservedWhileAllSheetRepresentationsDeduplicate(t *testing.T) {
	base := "https://docs.google.com/spreadsheets/d/aBc_123-4"
	query := mustNormalize(t, base+"/edit?usp=sharing&gid=17&utm_source=example")
	fragment := mustNormalize(t, base+"/view#gid=17")
	if query.NormalizedURL != base || query != fragment || query.URL != base+"#gid=17" {
		t.Fatalf("%+v %+v", query, fragment)
	}
	if got := mustNormalize(t, base+"#gid=not-a-number").URL; got != base {
		t.Fatal(got)
	}
}

func TestSheetAccountSelectorAndPublishedPage(t *testing.T) {
	id := "1SyntheticGradeSheet_0123456789-abc"
	canonical := GoogleSheetURL(id)
	selected := "https://docs.google.com/spreadsheets/u/2/d/" + id + "/edit#gid=17"
	if got := mustNormalize(t, selected); got.URL != canonical+"#gid=17" || got.NormalizedURL != canonical {
		t.Fatal(got)
	}
	published := mustNormalize(t, "https://docs.google.com/spreadsheets/d/e/"+id+"/pubhtml")
	if GoogleSheetID(published.NormalizedURL) != "" {
		t.Fatal("a published page is not an exportable spreadsheet")
	}
}

func TestAGoogleDriveFileNormalizesToTheSheetOfItsID(t *testing.T) {
	id := "1SyntheticDriveXlsx_0123456789-abc"
	sheet := "https://docs.google.com/spreadsheets/d/" + id
	for _, raw := range []string{
		"https://drive.google.com/file/d/" + id + "/view?usp=sharing",
		"https://drive.google.com/file/d/" + id,
		"https://drive.google.com/file/u/1/d/" + id + "/edit?utm_source=x",
		"https://drive.google.com/open?id=" + id + "&authuser=0",
	} {
		r := mustNormalize(t, raw)
		if r != (Resource{URL: "https://drive.google.com/file/d/" + id + "/view", NormalizedURL: sheet}) || GoogleSheetID(r.NormalizedURL) != id {
			t.Fatalf("%s: %+v", raw, r)
		}
	}
	if got := mustNormalize(t, sheet+"/edit").NormalizedURL; got != sheet {
		t.Fatal(got)
	}
	for _, other := range []string{
		"https://drive.google.com/drive/folders/" + id,
		"https://drive.google.com/file/d/short/view",
		"https://drive.google.com/open?id=short",
		"https://drive.google.com/uc?id=" + id,
	} {
		if got := GoogleSheetID(mustNormalize(t, other).NormalizedURL); got != "" {
			t.Fatalf("%s: %s", other, got)
		}
	}
}

func TestTheSheetIDComesOnlyFromANormalizedGoogleSheetsURL(t *testing.T) {
	id := "aBc_123-4"
	if got := GoogleSheetID(mustNormalize(t, "https://docs.google.com/spreadsheets/d/"+id+"/edit#gid=3").NormalizedURL); got != id {
		t.Fatal(got)
	}
	if GoogleSheetURL(id) != "https://docs.google.com/spreadsheets/d/"+id {
		t.Fatal(GoogleSheetURL(id))
	}
	for _, other := range []string{
		"https://docs.google.com/document/d/" + id,
		"https://docs.google.com/spreadsheets/d/",
		"https://example.org/spreadsheets/d/" + id,
		"https://docs.google.com/spreadsheets/d/" + id + "#gid=3",
		"https://docs.google.com/spreadsheets/d/" + strings.Repeat("a", 129),
	} {
		if got := GoogleSheetID(other); got != "" {
			t.Fatalf("%s: %s", other, got)
		}
	}
}

func TestLinksNormalizeHostStripTrackingFragmentsAndTrailingSlashesButRetainUsefulQuery(t *testing.T) {
	cases := map[string]string{
		" HTTPS://GITHUB.COM:443/example/?utm_source=app&tab=readme&fbclid=discard#intro ": "https://github.com/example?tab=readme",
		"https://github.com/example?%75tm_source=x&a=1":                                    "https://github.com/example?a=1",
		"https://example.org/page#section":                                                 "https://example.org/page",
		"https://[::1]/x":                                                                  "https://[::1]/x",
	}
	for raw, want := range cases {
		r := mustNormalize(t, raw)
		if r.URL != want || r.NormalizedURL != want {
			t.Fatalf("%q: %+v", raw, r)
		}
	}
	if got := mustNormalize(t, "https://github.com/").NormalizedURL; got != "https://github.com" {
		t.Fatal(got)
	}
}
