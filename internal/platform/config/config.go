// Package config reads the configuration from the environment: the same variable names and defaults as the Kotlin
// application.properties, so the Go image starts from the same .env (docs/go-rewrite/jobs-and-integrations.md,
// "Configuration"). Only DB_URL, DB_USER and DB_PASSWORD are required. A feature whose keys are missing is off and
// says so in the startup log; it never fails the start.
package config

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Config is every setting of Backend. Values that are constants in application.properties (no environment variable)
// are fields too, so tests can point them elsewhere; Load sets them to the Kotlin values.
type Config struct {
	DB   DB
	HTTP HTTP
	Node Node

	SiteOrigin      string // SITE_ORIGIN: the origin of the site's pages, whose requests may change data in its services
	FirebaseKeyPath string // FIREBASE_KEY_PATH; empty: pushes are logged, not sent

	ItmoID        ItmoID
	App           App
	MyItmo        MyItmo
	Connections   Connections
	Account       Account
	Moderation    Moderation
	Retention     Retention
	SportSections SportSections
	ClientVersion ClientVersion
	ReviewsSync   ReviewsSync
	ISU           ISU
	AISummary     AISummary
	SheetRules    SheetRules

	// features holds the FEATURE_<NAME>_ENABLED switches that were set; see FeatureEnabled.
	features map[string]bool
}

// DB is the connection to the local PostgreSQL. URL is DB_URL as the Kotlin deployment writes it
// (jdbc:postgresql://host:5432/name) or a postgres:// URL.
type DB struct {
	URL      string
	User     string
	Password string
	MaxConns int32 // DB_MAX_CONNS, default 20: nested transactions (InNewTx) need spare connections
}

// HTTP is the listener.
type HTTP struct {
	Port int // SERVER_PORT, default 8080
	// TrustedProxies are the peers whose X-Real-IP is believed (TRUSTED_PROXIES, comma-separated CIDRs). The default
	// is what the Kotlin code trusts: loopback and the site-local ranges.
	TrustedProxies []netip.Prefix
}

// Node is this instance among several hosts (docs/go-rewrite/multi-node.md).
type Node struct {
	Name string // NODE_NAME, default the host name; every response carries it as X-Node
}

// ItmoID is the verification of ITMO.ID access tokens.
type ItmoID struct {
	JWKSURL        string
	Issuer         string
	AllowedClients []string
	Enforce        bool // azp-mode enforce (true) or log (false)
}

// AppPlatformVersion is the environment fallback of one platform's version metadata.
type AppPlatformVersion struct {
	Version    string
	MinVersion string
	Note       string
}

// App is the environment fallback of the app version metadata: Android and iOS.
type App struct {
	Android AppPlatformVersion
	IOS     AppPlatformVersion
}

// MyItmo is the technical My ITMO account. RefreshToken only seeds an empty service_credentials row.
type MyItmo struct {
	RefreshToken string
}

// Connections is the connected clients feature (docs/contracts/connections.md).
type Connections struct {
	AgentEnabled         bool
	AgentDeliveryEnabled bool
	MCPEnabled           bool
	Liveness             time.Duration
	MaxPerClient         int
	WebIdle              time.Duration
	AdminMaxAge          time.Duration
	Audience             string
	IdentityPrivateKey   string // base64 of a PKCS#8 Ed25519 key; empty: the identity grant is unavailable
	IdentityKeyID        string
}

// IdentityKey is the key identity tokens are signed with, nil when IdentityPrivateKey is empty. PEM armour lines and
// whitespace are ignored, as the Kotlin parser ignored them. The error never carries the key.
func (c Connections) IdentityKey() (ed25519.PrivateKey, error) {
	if strings.TrimSpace(c.IdentityPrivateKey) == "" {
		return nil, nil
	}
	var body strings.Builder
	for _, line := range strings.Split(c.IdentityPrivateKey, "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, "\r"), "-----") {
			continue
		}
		body.WriteString(strings.Join(strings.Fields(line), ""))
	}
	der, err := base64.StdEncoding.DecodeString(body.String())
	if err != nil {
		if der, err = base64.RawStdEncoding.DecodeString(body.String()); err != nil {
			return nil, errors.New("config: the identity key is not base64")
		}
	}
	parsed, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, errors.New("config: the identity key is not a PKCS#8 private key")
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("config: the identity key is not an Ed25519 key")
	}
	return key, nil
}

// Account is account deletion.
type Account struct {
	RecentAuth time.Duration
}

// Moderation is the moderation machinery.
type Moderation struct {
	RevertWindow time.Duration
}

// Retention is how long technical logs live.
type Retention struct {
	SportUpdateLogDays int
	BatchSize          int
	SportAttemptDays   int
}

// SportSections is the sport sections queue.
type SportSections struct {
	CapShare   float64
	QueueOrder string // ALTERNATING or FIFO
}

// ClientVersion is the write throttle of the reported app build.
type ClientVersion struct {
	Refresh time.Duration
}

// ReviewsSync is the daily copy of teacher reviews from the Reviews project.
type ReviewsSync struct {
	Enabled        bool
	BaseURL        string
	RequestDelay   time.Duration
	ConnectTimeout time.Duration
	RequestTimeout time.Duration
}

// ISU is the access to ISU pages. KeycloakIdentity only seeds an empty service_credentials row.
type ISU struct {
	KeycloakIdentity   string
	BaseURL            string
	IdentityURL        string
	RequestDelay       time.Duration
	ConnectTimeout     time.Duration
	RequestTimeout     time.Duration
	UserAgent          string
	FlowLinkMaxMembers int // 0 turns the ISU approval of FLOW links off
}

// AISummary is the AI summaries of teacher reviews. APIKey only seeds an empty service_credentials row.
type AISummary struct {
	Enabled            bool
	Provider           string // AI_SUMMARY_PROVIDER: gemini (default) or host
	APIKey             string
	Model              string // the model Gemini is asked for; for host a label until the host names its own
	Socket             string // of the host provider, by default the one of the sheet rules
	HostTimeout        time.Duration
	BaseURL            string
	ProxyHost          string
	ProxyPort          int
	DailyRequestBudget int
	RequestDelay       time.Duration
	BudgetZone         string
	MaxInputReviews    int
	MaxInputChars      int
	MaxAttempts        int
	Temperature        float64
	MaxOutputTokens    int
	ThinkingBudget     *int
	ConnectTimeout     time.Duration
	RequestTimeout     time.Duration
}

// SheetRules is the AI rules of open Google Sheets through the host's sheet-analyzer.
type SheetRules struct {
	Enabled             bool
	SocketPath          string
	Model               string // a label of stored rules only: the analyzer picks its model itself
	DailyBudget         int
	UserRequestsPerHour int
	StaleAfter          time.Duration
	MaxAttempts         int
	FingerprintTimeout  time.Duration
	AnalyzeTimeout      time.Duration
}

// BrowserUserAgent is what ISU sees: it serves its pages only to browser user agents.
const BrowserUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36"

// DefaultTrustedProxies is loopback and Java's site-local ranges, the peers the Kotlin ClientAddress trusts.
const DefaultTrustedProxies = "127.0.0.0/8,::1/128,10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,fec0::/10"

// FromEnv is Load over the process environment.
func FromEnv() (*Config, error) { return Load(os.LookupEnv, os.Environ()) }

// Load reads the configuration. lookup resolves one variable; names lists the environment as NAME=value pairs and
// is used only to find the FEATURE_<NAME>_ENABLED switches. An error names the variable, never its value.
func Load(lookup func(string) (string, bool), names []string) (*Config, error) {
	r := &reader{lookup: lookup}
	c := &Config{
		DB: DB{
			URL:      r.required("DB_URL"),
			User:     r.required("DB_USER"),
			Password: r.required("DB_PASSWORD"),
			MaxConns: int32(r.integer("DB_MAX_CONNS", 20)),
		},
		HTTP:            HTTP{Port: r.integer("SERVER_PORT", 8080)},
		Node:            Node{Name: r.str("NODE_NAME", "")},
		SiteOrigin:      r.str("SITE_ORIGIN", "https://widgets.alllexey.dev"),
		FirebaseKeyPath: r.str("FIREBASE_KEY_PATH", ""),
		ItmoID: ItmoID{
			JWKSURL:        "https://id.itmo.ru/auth/realms/itmo/protocol/openid-connect/certs",
			Issuer:         "https://id.itmo.ru/auth/realms/itmo",
			AllowedClients: []string{"student-personal-cabinet"},
			Enforce:        true,
		},
		App: App{
			Android: AppPlatformVersion{r.str("APP_VERSION", "2.1"), r.str("MIN_APP_VERSION", "2.1"), r.str("APP_VERSION_NOTE", "")},
			IOS:     AppPlatformVersion{r.str("IOS_APP_VERSION", "2.3"), r.str("IOS_MIN_APP_VERSION", "2.3"), r.str("IOS_APP_VERSION_NOTE", "")},
		},
		MyItmo: MyItmo{RefreshToken: r.str("MY_ITMO_REFRESH_TOKEN", "")},
		Connections: Connections{
			AgentEnabled:         r.boolean("AGENT_ENABLED", true),
			AgentDeliveryEnabled: r.boolean("AGENT_DELIVERY_ENABLED", false),
			MCPEnabled:           r.boolean("MCP_ENABLED", true),
			Liveness:             3 * time.Minute,
			MaxPerClient:         5,
			WebIdle:              r.duration("WEB_CONNECTION_IDLE", 30*24*time.Hour),
			AdminMaxAge:          r.duration("WEB_ADMIN_MAX_AGE", 30*24*time.Hour),
			Audience:             "https://widgets.alllexey.dev",
			IdentityPrivateKey:   r.str("CONNECTIONS_IDENTITY_KEY", ""),
			IdentityKeyID:        r.str("CONNECTIONS_IDENTITY_KEY_ID", "identity-1"),
		},
		Account:    Account{RecentAuth: r.duration("ACCOUNT_RECENT_AUTH", 10*time.Minute)},
		Moderation: Moderation{RevertWindow: 10 * time.Minute},
		Retention: Retention{
			SportUpdateLogDays: r.integer("SPORT_UPDATE_LOG_RETENTION_DAYS", 90),
			BatchSize:          r.integer("TECHNICAL_LOG_RETENTION_BATCH_SIZE", 1000),
			SportAttemptDays:   r.integer("SPORT_ATTEMPT_RETENTION_DAYS", 30),
		},
		SportSections: SportSections{
			CapShare:   r.float("SPORT_SECTION_CAP_SHARE", 0.5),
			QueueOrder: strings.ToUpper(r.str("SPORT_SECTION_QUEUE_ORDER", "alternating")),
		},
		ClientVersion: ClientVersion{Refresh: time.Hour},
		ReviewsSync: ReviewsSync{
			Enabled:        r.boolean("REVIEWS_SYNC_ENABLED", false),
			BaseURL:        r.str("REVIEWS_SYNC_BASE_URL", "https://reviews.work.gd"),
			RequestDelay:   r.duration("REVIEWS_SYNC_REQUEST_DELAY", 1500*time.Millisecond),
			ConnectTimeout: 10 * time.Second,
			RequestTimeout: 30 * time.Second,
		},
		ISU: ISU{
			KeycloakIdentity:   r.str("ISU_KEYCLOAK_IDENTITY", ""),
			BaseURL:            "https://isu.ifmo.ru",
			IdentityURL:        "https://id.itmo.ru/auth/realms/itmo/",
			RequestDelay:       2 * time.Second,
			ConnectTimeout:     10 * time.Second,
			RequestTimeout:     30 * time.Second,
			UserAgent:          BrowserUserAgent,
			FlowLinkMaxMembers: 50,
		},
		AISummary: AISummary{
			Enabled:            r.boolean("AI_SUMMARY_ENABLED", false),
			Provider:           strings.ToLower(r.str("AI_SUMMARY_PROVIDER", "gemini")),
			APIKey:             r.str("GEMINI_API_KEY", ""),
			Model:              r.str("AI_SUMMARY_MODEL", ""),
			Socket:             r.str("AI_SUMMARY_SOCKET", r.str("SHEET_ANALYZER_SOCKET", "")),
			HostTimeout:        420 * time.Second,
			BaseURL:            "https://generativelanguage.googleapis.com",
			ProxyHost:          r.str("GEMINI_PROXY_HOST", ""),
			ProxyPort:          r.integer("GEMINI_PROXY_PORT", 3128),
			DailyRequestBudget: r.integer("AI_SUMMARY_DAILY_BUDGET", 0),
			RequestDelay:       r.duration("AI_SUMMARY_REQUEST_DELAY", 10*time.Second),
			BudgetZone:         "America/Los_Angeles",
			MaxInputReviews:    60,
			MaxInputChars:      60_000,
			MaxAttempts:        3,
			Temperature:        0.2,
			MaxOutputTokens:    r.integer("GEMINI_MAX_OUTPUT_TOKENS", 2048),
			ThinkingBudget:     r.optionalInteger("GEMINI_THINKING_BUDGET"),
			ConnectTimeout:     10 * time.Second,
			RequestTimeout:     90 * time.Second,
		},
		SheetRules: SheetRules{
			Enabled:             r.boolean("SHEET_RULES_ENABLED", false),
			SocketPath:          r.str("SHEET_ANALYZER_SOCKET", ""),
			Model:               r.str("SHEET_ANALYZER_MODEL", "claude-sonnet-5-5"),
			DailyBudget:         r.integer("SHEET_RULES_DAILY_BUDGET", 0),
			UserRequestsPerHour: r.integer("SHEET_RULES_USER_REQUESTS_PER_HOUR", 5),
			StaleAfter:          r.duration("SHEET_RULES_STALE_AFTER", 24*time.Hour),
			MaxAttempts:         3,
			FingerprintTimeout:  120 * time.Second,
			AnalyzeTimeout:      480 * time.Second,
		},
		features: map[string]bool{},
	}
	// The variable the model had while Gemini was the only provider.
	if c.AISummary.Model == "" && c.AISummary.Provider == "gemini" {
		c.AISummary.Model = r.str("GEMINI_MODEL", "")
	}
	c.HTTP.TrustedProxies = r.prefixes("TRUSTED_PROXIES", DefaultTrustedProxies)
	for _, pair := range names {
		name, value, _ := strings.Cut(pair, "=")
		if feature, ok := featureOf(name); ok {
			on, err := parseBool(value)
			if err != nil {
				r.fail(name, "must be true or false")
				continue
			}
			c.features[feature] = on
		}
	}
	if c.Node.Name == "" {
		c.Node.Name = hostName()
	}
	c.validate(r)
	if len(r.problems) > 0 {
		sort.Strings(r.problems)
		return nil, errors.New("configuration: " + strings.Join(r.problems, "; "))
	}
	return c, nil
}

var (
	featureName = regexp.MustCompile(`^FEATURE_([A-Z][A-Z0-9_]*)_ENABLED$`)
	nodeName    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

func featureOf(env string) (string, bool) {
	m := featureName.FindStringSubmatch(env)
	if m == nil {
		return "", false
	}
	return strings.ToLower(m[1]), true
}

// FeatureEnabled reports the FEATURE_<NAME>_ENABLED switch of a module; name is the module's Name, in lower snake
// case. A switch that is not set is on.
func (c *Config) FeatureEnabled(name string) bool {
	on, set := c.features[strings.ToLower(name)]
	return !set || on
}

// Features lists the FEATURE_<NAME>_ENABLED switches that were set (and the ones SetFeature put in), by <name> in
// lower snake case, with their values. App compares the names with its modules, so a switch that names no module
// (a typo such as FEATURE_USER_ENABLED) is reported instead of passing silently.
func (c *Config) Features() map[string]bool { return maps.Clone(c.features) }

// SetFeature turns a module switch on or off in code; tests use it.
func (c *Config) SetFeature(name string, on bool) {
	if c.features == nil {
		c.features = map[string]bool{}
	}
	c.features[strings.ToLower(name)] = on
}

// FeatureEnv is the environment variable of a module's switch.
func FeatureEnv(name string) string { return "FEATURE_" + strings.ToUpper(name) + "_ENABLED" }

func hostName() string {
	name, err := os.Hostname()
	if err != nil || !nodeName.MatchString(name) {
		return "node"
	}
	return name
}

// validate keeps the bounds the Kotlin configuration classes check whatever the switches say. Settings a feature
// needs only when it is on are that module's to check: without them it reports itself off.
func (c *Config) validate(r *reader) {
	check := func(ok bool, name, rule string) {
		if !ok {
			r.fail(name, rule)
		}
	}
	check(nodeName.MatchString(c.Node.Name), "NODE_NAME", "must be 1-64 characters of A-Z, a-z, 0-9, ., _ and -")
	check(c.HTTP.Port > 0 && c.HTTP.Port < 65536, "SERVER_PORT", "must be a port")
	check(c.DB.MaxConns >= 4, "DB_MAX_CONNS", "must be at least 4")
	check(webOrigin(c.SiteOrigin), "SITE_ORIGIN", "must be an http(s) origin: scheme and host, no path")
	check(c.Connections.WebIdle > 0, "WEB_CONNECTION_IDLE", "must be positive")
	check(c.Connections.AdminMaxAge > 0, "WEB_ADMIN_MAX_AGE", "must be positive")
	check(nodeName.MatchString(c.Connections.IdentityKeyID), "CONNECTIONS_IDENTITY_KEY_ID", "must be 1-64 characters of A-Z, a-z, 0-9, ., _ and -")
	_, keyErr := c.Connections.IdentityKey()
	check(keyErr == nil, "CONNECTIONS_IDENTITY_KEY", "must be base64 of a PKCS#8 Ed25519 private key")
	check(c.Account.RecentAuth > 0, "ACCOUNT_RECENT_AUTH", "must be positive")
	check(c.Retention.SportUpdateLogDays > 0, "SPORT_UPDATE_LOG_RETENTION_DAYS", "must be positive")
	check(c.Retention.BatchSize > 0, "TECHNICAL_LOG_RETENTION_BATCH_SIZE", "must be positive")
	check(c.Retention.SportAttemptDays > 0, "SPORT_ATTEMPT_RETENTION_DAYS", "must be positive")
	check(c.SportSections.CapShare > 0 && c.SportSections.CapShare <= 1, "SPORT_SECTION_CAP_SHARE", "must be in (0, 1]")
	check(c.SportSections.QueueOrder == "ALTERNATING" || c.SportSections.QueueOrder == "FIFO", "SPORT_SECTION_QUEUE_ORDER", "must be alternating or fifo")
	check(webURL(c.ReviewsSync.BaseURL), "REVIEWS_SYNC_BASE_URL", "must be an http(s) URL")
	check(c.ReviewsSync.RequestDelay >= 0, "REVIEWS_SYNC_REQUEST_DELAY", "must not be negative")
	check(c.AISummary.RequestDelay >= 0, "AI_SUMMARY_REQUEST_DELAY", "must not be negative")
	check(c.AISummary.MaxOutputTokens >= 256 && c.AISummary.MaxOutputTokens <= 65536, "GEMINI_MAX_OUTPUT_TOKENS", "must be between 256 and 65536")
	check(c.AISummary.ThinkingBudget == nil || *c.AISummary.ThinkingBudget >= 0, "GEMINI_THINKING_BUDGET", "must not be negative")
	check(c.SheetRules.UserRequestsPerHour >= 1 && c.SheetRules.UserRequestsPerHour <= 1000, "SHEET_RULES_USER_REQUESTS_PER_HOUR", "must be between 1 and 1000")
	check(c.SheetRules.StaleAfter >= time.Minute, "SHEET_RULES_STALE_AFTER", "must be at least a minute")
}

func webURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// webOrigin: s as a browser writes it in the Origin header.
func webOrigin(s string) bool {
	u, err := url.Parse(s)
	return err == nil && webURL(s) && s == u.Scheme+"://"+strings.ToLower(u.Host)
}

type reader struct {
	lookup   func(string) (string, bool)
	problems []string
}

func (r *reader) fail(name, rule string) { r.problems = append(r.problems, name+" "+rule) }

// get is the value of a variable; like a Spring placeholder, an empty value is a value, not an absence.
func (r *reader) get(name string) (string, bool) {
	v, ok := r.lookup(name)
	return strings.TrimSpace(v), ok
}

func (r *reader) required(name string) string {
	v, ok := r.get(name)
	if !ok || v == "" {
		r.fail(name, "is required")
	}
	return v
}

func (r *reader) str(name, def string) string {
	if v, ok := r.get(name); ok {
		return v
	}
	return def
}

func (r *reader) boolean(name string, def bool) bool {
	v, ok := r.get(name)
	if !ok || v == "" {
		return def
	}
	b, err := parseBool(v)
	if err != nil {
		r.fail(name, "must be true or false")
		return def
	}
	return b
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "on", "yes", "1":
		return true, nil
	case "false", "off", "no", "0":
		return false, nil
	}
	return false, errors.New("not a boolean")
}

func (r *reader) integer(name string, def int) int {
	v, ok := r.get(name)
	if !ok || v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail(name, "must be an integer")
		return def
	}
	return n
}

func (r *reader) optionalInteger(name string) *int {
	v, ok := r.get(name)
	if !ok || v == "" {
		return nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail(name, "must be an integer")
		return nil
	}
	return &n
}

func (r *reader) float(name string, def float64) float64 {
	v, ok := r.get(name)
	if !ok || v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		r.fail(name, "must be a number")
		return def
	}
	return f
}

func (r *reader) duration(name string, def time.Duration) time.Duration {
	v, ok := r.get(name)
	if !ok || v == "" {
		return def
	}
	d, err := ParseDuration(v)
	if err != nil {
		r.fail(name, "must be a duration such as 30d, 10m or 1500ms")
		return def
	}
	return d
}

func (r *reader) prefixes(name, def string) []netip.Prefix {
	v, ok := r.get(name)
	if !ok || v == "" {
		v = def
	}
	var out []netip.Prefix
	for _, part := range strings.Split(v, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			if addr, addrErr := netip.ParseAddr(part); addrErr == nil {
				p, err = addr.Prefix(addr.BitLen())
			}
		}
		if err != nil {
			r.fail(name, "must be a comma-separated list of addresses or CIDR networks")
			return nil
		}
		out = append(out, p.Masked())
	}
	return out
}

var simpleDuration = regexp.MustCompile(`^([+-]?\d+)(ns|us|ms|s|m|h|d)?$`)

// ParseDuration reads a duration the way Spring does: a number with a unit (ns, us, ms, s, m, h, d), a bare number
// of milliseconds, or ISO-8601 (PT15M, P1D).
func ParseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if m := simpleDuration.FindStringSubmatch(strings.ToLower(s)); m != nil {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return 0, err
		}
		unit := map[string]time.Duration{
			"ns": time.Nanosecond, "us": time.Microsecond, "ms": time.Millisecond, "": time.Millisecond,
			"s": time.Second, "m": time.Minute, "h": time.Hour, "d": 24 * time.Hour,
		}[m[2]]
		return time.Duration(n) * unit, nil
	}
	return parseISODuration(s)
}

var isoDuration = regexp.MustCompile(`^([+-]?)P(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+(?:\.\d+)?)S)?)?$`)

func parseISODuration(s string) (time.Duration, error) {
	m := isoDuration.FindStringSubmatch(strings.ToUpper(s))
	if m == nil || (m[2] == "" && m[3] == "" && m[4] == "" && m[5] == "") {
		return 0, fmt.Errorf("not a duration")
	}
	var total time.Duration
	add := func(text string, unit time.Duration) {
		if text != "" {
			f, _ := strconv.ParseFloat(text, 64)
			total += time.Duration(f * float64(unit))
		}
	}
	add(m[2], 24*time.Hour)
	add(m[3], time.Hour)
	add(m[4], time.Minute)
	add(m[5], time.Second)
	if m[1] == "-" {
		total = -total
	}
	return total, nil
}

// PostgresURL is the pgx connection URL of the database: DB_URL in either form with DB_USER and DB_PASSWORD put in.
// Of the query parameters only sslmode is carried over; the others are JDBC driver settings.
func (d DB) PostgresURL() (string, error) {
	raw := strings.TrimPrefix(d.URL, "jdbc:")
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgresql" && u.Scheme != "postgres") || u.Host == "" {
		return "", errors.New("configuration: DB_URL must be jdbc:postgresql://host:port/database or postgres://host:port/database")
	}
	out := url.URL{Scheme: "postgres", Host: u.Host, Path: u.Path, User: url.UserPassword(d.User, d.Password)}
	if mode := u.Query().Get("sslmode"); mode != "" {
		out.RawQuery = url.Values{"sslmode": {mode}}.Encode()
	}
	return out.String(), nil
}
