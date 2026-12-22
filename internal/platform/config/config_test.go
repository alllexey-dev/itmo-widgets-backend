package config

import (
	"strings"
	"testing"
	"time"
)

func env(pairs ...string) (func(string) (string, bool), []string) {
	m := map[string]string{"DB_URL": "jdbc:postgresql://database:5432/itmowidgets", "DB_USER": "app", "DB_PASSWORD": "p@ss/word"}
	for i := 0; i < len(pairs); i += 2 {
		m[pairs[i]] = pairs[i+1]
	}
	var names []string
	for k, v := range m {
		names = append(names, k+"="+v)
	}
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }, names
}

func TestOnlyTheDatabaseIsRequired(t *testing.T) {
	c, err := Load(env())
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTP.Port != 8080 || c.App.Android.Version != "2.1" || c.App.IOS.MinVersion != "2.3" ||
		!c.Connections.AgentEnabled || c.Connections.AgentDeliveryEnabled || c.Connections.WebIdle != 30*24*time.Hour || c.Connections.AdminMaxAge != 30*24*time.Hour ||
		c.Account.RecentAuth != 10*time.Minute || c.Retention.SportUpdateLogDays != 90 || c.SportSections.QueueOrder != "ALTERNATING" ||
		c.ReviewsSync.Enabled || c.ReviewsSync.RequestDelay != 1500*time.Millisecond || c.AISummary.ProxyPort != 3128 ||
		c.AISummary.ThinkingBudget != nil || c.AISummary.Provider != "gemini" || c.SheetRules.Model != "claude-sonnet-5-5" ||
		c.SheetRules.StaleAfter != 24*time.Hour || !c.ItmoID.Enforce || len(c.HTTP.TrustedProxies) != 6 {
		t.Fatalf("defaults differ: %+v", c)
	}
	if _, err := Load(func(string) (string, bool) { return "", false }, nil); err == nil ||
		!strings.Contains(err.Error(), "DB_URL is required") || !strings.Contains(err.Error(), "DB_PASSWORD is required") {
		t.Fatalf("got %v", err)
	}
}

func TestValuesAreReadAndProblemsNameTheVariableOnly(t *testing.T) {
	c, err := Load(env("WEB_CONNECTION_IDLE", "45d", "AGENT_ENABLED", "false", "AGENT_DELIVERY_ENABLED", "true", "GEMINI_THINKING_BUDGET", "0",
		"SPORT_SECTION_QUEUE_ORDER", "fifo", "NODE_NAME", "n2", "TRUSTED_PROXIES", "10.77.0.0/24, 127.0.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Connections.WebIdle != 45*24*time.Hour || c.Connections.AgentEnabled || !c.Connections.AgentDeliveryEnabled || *c.AISummary.ThinkingBudget != 0 ||
		c.SportSections.QueueOrder != "FIFO" || c.Node.Name != "n2" || len(c.HTTP.TrustedProxies) != 2 {
		t.Fatalf("got %+v", c)
	}
	_, err = Load(env("SPORT_UPDATE_LOG_RETENTION_DAYS", "secret-value", "WEB_ADMIN_MAX_AGE", "soon"))
	if err == nil || strings.Contains(err.Error(), "secret-value") ||
		!strings.Contains(err.Error(), "SPORT_UPDATE_LOG_RETENTION_DAYS must be an integer") || !strings.Contains(err.Error(), "WEB_ADMIN_MAX_AGE") {
		t.Fatalf("got %v", err)
	}
}

func TestSiteOriginIsWhatABrowserSends(t *testing.T) {
	for value, ok := range map[string]bool{"https://dev.widgets.example": true, "http://localhost:5173": true,
		"https://widgets.example/": false, "https://widgets.example/app": false, "https://Widgets.example": false, "widgets.example": false} {
		c, err := Load(env("SITE_ORIGIN", value))
		if (err == nil) != ok || (ok && c.SiteOrigin != value) {
			t.Errorf("%s: %v", value, err)
		}
	}
	if c, err := Load(env()); err != nil || c.SiteOrigin != "https://widgets.alllexey.dev" {
		t.Errorf("default %v", err)
	}
}

func TestAnEmptyOptionalValueIsTheDefault(t *testing.T) {
	c, err := Load(env("GEMINI_MODEL", "gemini-x", "SHEET_ANALYZER_SOCKET", "/run/a.sock"))
	if err != nil || c.AISummary.Provider != "gemini" || c.AISummary.Model != "gemini-x" || c.AISummary.Socket != "/run/a.sock" {
		t.Fatalf("%+v %v", c.AISummary, err)
	}
	c, err = Load(env("AI_SUMMARY_PROVIDER", "Host", "GEMINI_MODEL", "gemini-x", "SHEET_ANALYZER_SOCKET", "/run/a.sock",
		"AI_SUMMARY_SOCKET", "/run/b.sock"))
	if err != nil || c.AISummary.Provider != "host" || c.AISummary.Model != "" || c.AISummary.Socket != "/run/b.sock" {
		t.Fatalf("%+v %v", c.AISummary, err)
	}
	c, err = Load(env("GEMINI_PROXY_PORT", "", "AI_SUMMARY_ENABLED", "", "SHEET_RULES_DAILY_BUDGET", ""))
	if err != nil {
		t.Fatal(err)
	}
	if c.AISummary.ProxyPort != 3128 || c.AISummary.Enabled || c.SheetRules.DailyBudget != 0 {
		t.Fatalf("got %+v", c.AISummary)
	}
}

func TestFeatureSwitches(t *testing.T) {
	c, err := Load(env("FEATURE_SPORT_AUTOMATION_ENABLED", "false", "FEATURE_LINKS_ENABLED", "true"))
	if err != nil {
		t.Fatal(err)
	}
	if c.FeatureEnabled("sport_automation") || !c.FeatureEnabled("links") || !c.FeatureEnabled("users") {
		t.Fatal("switches")
	}
	if FeatureEnv("sport_automation") != "FEATURE_SPORT_AUTOMATION_ENABLED" {
		t.Fatal(FeatureEnv("sport_automation"))
	}
	if got := c.Features(); len(got) != 2 || got["sport_automation"] || !got["links"] {
		t.Fatalf("features %v", got)
	}
	c.Features()["users"] = false
	if !c.FeatureEnabled("users") {
		t.Fatal("Features returned the map itself")
	}
	if _, err := Load(env("FEATURE_LINKS_ENABLED", "maybe")); err == nil {
		t.Fatal("a bad switch was accepted")
	}
}

func TestDurations(t *testing.T) {
	cases := map[string]time.Duration{
		"30d": 30 * 24 * time.Hour, "10m": 10 * time.Minute, "1500ms": 1500 * time.Millisecond, "2s": 2 * time.Second,
		"1h": time.Hour, "250": 250 * time.Millisecond, "PT15M": 15 * time.Minute, "P1DT2H": 26 * time.Hour, "pt1.5s": 1500 * time.Millisecond,
	}
	for in, want := range cases {
		got, err := ParseDuration(in)
		if err != nil || got != want {
			t.Errorf("%s: got %v %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "soon", "P", "10 minutes"} {
		if _, err := ParseDuration(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPostgresURL(t *testing.T) {
	d := DB{URL: "jdbc:postgresql://database:5432/itmowidgets?sslmode=disable&stringtype=unspecified", User: "app", Password: "p@ss/word"}
	got, err := d.PostgresURL()
	if err != nil || got != "postgres://app:p%40ss%2Fword@database:5432/itmowidgets?sslmode=disable" {
		t.Fatalf("got %q %v", got, err)
	}
	d.URL = "postgres://localhost:5432/x"
	if got, err := d.PostgresURL(); err != nil || got != "postgres://app:p%40ss%2Fword@localhost:5432/x" {
		t.Fatalf("got %q %v", got, err)
	}
	d.URL = "mysql://x/y"
	if _, err := d.PostgresURL(); err == nil {
		t.Fatal("accepted")
	}
}
