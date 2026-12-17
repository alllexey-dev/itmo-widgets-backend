package reviewsync

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
)

// Comment is one provider review; strings are trimmed and blank optional strings are nil.
type Comment struct {
	ID int64
	// DateRaw is the provider's date as written; empty when it has none.
	DateRaw      string
	Text         string
	SubjectTitle *string
	SourceTitle  *string
	SourceLink   *string
}

// Teacher is a provider teacher with the reviews it lists, in the provider's order.
type Teacher struct {
	ID       int64
	Name     string
	Comments []Comment
}

// Registry is the answer of the registry: NotModified, or the ISU teacher ids (unique, ascending) and the new ETag.
type Registry struct {
	NotModified bool
	ETag        *string
	TeacherIDs  []int64
}

// Client is the Reviews project.
type Client interface {
	// Registry is the list of teachers, or NotModified when etag (nil for none) is still current.
	Registry(ctx context.Context, etag *string) (Registry, error)
	// Teacher is the teacher with its reviews; nil when the provider no longer knows it.
	Teacher(ctx context.Context, id int64) (*Teacher, error)
}

// Category is a bounded operational category, never a provider message or payload.
type Category string

const (
	Network     Category = "NETWORK"
	HTTP        Category = "HTTP"
	Mapping     Category = "MAPPING"
	Persistence Category = "PERSISTENCE"
	Internal    Category = "INTERNAL"
)

// Failure is a failed sync step.
type Failure struct {
	Category Category
	Where    string
	Status   int // 0 for none
}

func (f *Failure) Error() string { return "reviews sync failed: " + f.Summary() }

// Summary is a short technical line such as `HTTP 503 /teacher/100123`, safe for logs and the admin page.
func (f *Failure) Summary() string {
	parts := []string{string(f.Category)}
	if f.Status != 0 {
		parts = append(parts, strconv.Itoa(f.Status))
	}
	if f.Where != "" {
		parts = append(parts, f.Where)
	}
	return strings.Join(parts, " ")
}

// ErrInTransaction is a call of the client inside a database transaction: a programming error.
var ErrInTransaction = errors.New("reviewsync: Reviews I/O requires no transaction")

// UserAgent names the sync to the Reviews project.
const UserAgent = "ITMO.Widgets reviews sync (+https://widgets.alllexey.dev)"

const (
	maxBody = 5 << 20
	maxETag = 200
	// The ISU range of Reviews teacher ids; smaller ids are the provider's own teachers without ISU.
	isuMin = 100_000
	isuMax = 9_999_999
)

// HTTPClient is the Reviews project over HTTP.
type HTTPClient struct {
	base string
	http *outbound.Client
}

// NewHTTPClient is the client of cfg.BaseURL.
func NewHTTPClient(cfg config.ReviewsSync) (*HTTPClient, error) {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if u, err := url.Parse(base); err != nil || u.Host == "" {
		return nil, fmt.Errorf("reviewsync: the base URL is not an absolute URL")
	}
	c := outbound.New(outbound.Options{
		ConnectTimeout: cfg.ConnectTimeout,
		Timeout:        cfg.RequestTimeout,
		MaxBody:        maxBody,
		Redirects:      outbound.RedirectNormal,
	})
	return &HTTPClient{base: base, http: c}, nil
}

type registryPayload struct {
	Original   map[string]*int64 `json:"original"`
	Normalized map[string]*int64 `json:"normalized"`
}

type teacherPayload struct {
	ID       *int64             `json:"id"`
	Name     *string            `json:"name"`
	Comments *[]*commentPayload `json:"comments"`
}

type commentPayload struct {
	ID      *int64         `json:"id"`
	Date    *string        `json:"date"`
	Text    *string        `json:"text"`
	Subject *titledPayload `json:"subject"`
	Source  *titledPayload `json:"source"`
}

type titledPayload struct {
	Title *string `json:"title"`
	Link  *string `json:"link"`
}

func (c *HTTPClient) Registry(ctx context.Context, etag *string) (Registry, error) {
	const path = "/registry"
	resp, err := c.send(ctx, path, etag)
	if err != nil {
		return Registry{}, err
	}
	switch resp.Status {
	case http.StatusNotModified:
		return Registry{NotModified: true}, nil
	case http.StatusOK:
		var payload *registryPayload
		if jsonx.Unmarshal(resp.Body, &payload) != nil || payload == nil {
			return Registry{}, &Failure{Category: Mapping, Where: path}
		}
		var ids []int64
		for _, names := range []map[string]*int64{payload.Original, payload.Normalized} {
			for _, id := range names {
				if id != nil && *id >= isuMin && *id <= isuMax {
					ids = append(ids, *id)
				}
			}
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) == 0 {
			return Registry{}, &Failure{Category: Mapping, Where: path + " empty"}
		}
		var tag *string
		if t := strings.TrimSpace(resp.Header.Get("ETag")); t != "" && len([]rune(t)) <= maxETag {
			tag = &t
		}
		return Registry{ETag: tag, TeacherIDs: ids}, nil
	default:
		return Registry{}, &Failure{Category: HTTP, Where: path, Status: resp.Status}
	}
}

func (c *HTTPClient) Teacher(ctx context.Context, id int64) (*Teacher, error) {
	path := "/teacher/" + strconv.FormatInt(id, 10)
	resp, err := c.send(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	switch resp.Status {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusOK:
		var payload *teacherPayload
		if jsonx.Unmarshal(resp.Body, &payload) != nil || payload == nil {
			return nil, &Failure{Category: Mapping, Where: path}
		}
		if payload.ID == nil || *payload.ID != id || payload.Comments == nil {
			return nil, &Failure{Category: Mapping, Where: path}
		}
		name := "#" + strconv.FormatInt(id, 10)
		if n := clean(payload.Name); n != nil {
			name = *n
		}
		t := &Teacher{ID: id, Name: name, Comments: []Comment{}}
		for _, p := range *payload.Comments {
			if p == nil || p.ID == nil {
				return nil, &Failure{Category: Mapping, Where: path}
			}
			text := clean(p.Text)
			if text == nil {
				continue
			}
			comment := Comment{ID: *p.ID, Text: *text}
			if d := clean(p.Date); d != nil {
				comment.DateRaw = *d
			}
			if p.Subject != nil {
				comment.SubjectTitle = clean(p.Subject.Title)
			}
			if p.Source != nil {
				comment.SourceTitle = clean(p.Source.Title)
				if link := clean(p.Source.Link); link != nil && isWebLink(*link) {
					comment.SourceLink = link
				}
			}
			t.Comments = append(t.Comments, comment)
		}
		return t, nil
	default:
		return nil, &Failure{Category: HTTP, Where: path, Status: resp.Status}
	}
}

func (c *HTTPClient) send(ctx context.Context, path string, etag *string) (*outbound.Response, error) {
	header := http.Header{}
	header.Set("User-Agent", UserAgent)
	header.Set("Accept", "application/json")
	if etag != nil {
		header.Set("If-None-Match", *etag)
	}
	u, err := url.Parse(c.base + path)
	if err != nil {
		return nil, fmt.Errorf("reviewsync: request URL: %w", err)
	}
	resp, err := c.http.Send(ctx, outbound.Request{
		URL:      u,
		Header:   header,
		ReadBody: func(status int) bool { return status == http.StatusOK },
	})
	if errors.Is(err, outbound.ErrInTransaction) {
		return nil, ErrInTransaction
	}
	if err != nil {
		return nil, &Failure{Category: Network, Where: path}
	}
	if resp.BodyState == outbound.BodyTooLarge {
		return nil, &Failure{Category: Mapping, Where: path}
	}
	return resp, nil
}

// clean drops NUL characters and surrounding whitespace; a blank result is nil.
func clean(value *string) *string {
	if value == nil {
		return nil
	}
	s := strings.TrimFunc(strings.ReplaceAll(*value, "\x00", ""), isSpace)
	if s == "" {
		return nil
	}
	return &s
}

// isSpace is the whitespace Kotlin's trim drops: Unicode separators, the ASCII controls \t-\r and \x1c-\x1f.
func isSpace(r rune) bool {
	return r == ' ' || (r >= '\t' && r <= '\r') || (r >= 0x1c && r <= 0x1f) ||
		unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

// isWebLink accepts an http(s) URL with a host name, as java.net.URI parses one: no spaces, controls or characters
// a URI never holds unescaped, and a host of letters, digits, dots and hyphens (or a bracketed IP).
func isWebLink(value string) bool {
	for _, r := range value {
		if r <= ' ' || r == 0x7f || strings.ContainsRune("\"<>\\^`{|}", r) || unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	u, err := url.Parse(value)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := u.Host
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	if strings.HasPrefix(host, "[") {
		return u.Hostname() != ""
	}
	name := u.Hostname()
	if name == "" {
		return false
	}
	for _, r := range name {
		if !(r == '.' || r == '-' || r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))) {
			return false
		}
	}
	return true
}
