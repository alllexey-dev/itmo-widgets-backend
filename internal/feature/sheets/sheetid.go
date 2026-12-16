package sheets

import (
	"regexp"
	"strings"
)

// The sheet id helpers of the links URL policy (links.GoogleSheetID and GoogleSheetURL): sheets may not import links,
// and both read the same normalized form, so the two copies must stay equal.
const sheetsPrefix = "https://docs.google.com/spreadsheets/d/"

var sheetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// googleSheetID is the sheet id of a normalized Google Sheets URL; "" for any other resource.
func googleSheetID(normalizedURL string) string {
	id, ok := strings.CutPrefix(normalizedURL, sheetsPrefix)
	if !ok || !sheetIDPattern.MatchString(id) {
		return ""
	}
	return id
}

// googleSheetURL is the normalized URL of the Google sheet id.
func googleSheetURL(id string) string { return sheetsPrefix + id }
