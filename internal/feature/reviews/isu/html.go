package isu

import (
	"bytes"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/unicode"
)

// page is a parsed ISU page. The few selectors the client needs are written out by hand; they match the way Jsoup
// matched them in Kotlin: attribute values compare case-insensitively, element and class names too.
type page struct {
	root *html.Node
}

// parsePage reads body as HTML. The encoding is the byte order mark's, else the one a meta tag declares, else UTF-8,
// as Jsoup decided when it was given no charset.
func parsePage(body []byte) (*page, error) {
	enc, name, certain := charset.DetermineEncoding(body, "")
	if !certain && name == "windows-1252" {
		// DetermineEncoding falls back to windows-1252 when nothing is declared; Jsoup falls back to UTF-8.
		enc = unicode.UTF8
	}
	root, err := html.Parse(enc.NewDecoder().Reader(bytes.NewReader(body)))
	if err != nil {
		return nil, err
	}
	return &page{root: root}, nil
}

// walk calls fn for every element under n in document order; fn returns false to stop.
func walk(n *html.Node, fn func(*html.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && !fn(c) {
			return false
		}
		if !walk(c, fn) {
			return false
		}
	}
	return true
}

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	var found *html.Node
	walk(n, func(e *html.Node) bool {
		if match(e) {
			found = e
			return false
		}
		return true
	})
	return found
}

func findAll(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	walk(n, func(e *html.Node) bool {
		if match(e) {
			out = append(out, e)
		}
		return true
	})
	return out
}

func attr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, true
		}
	}
	return "", false
}

func is(n *html.Node, tag string) bool { return strings.EqualFold(n.Data, tag) }

// hasClass is `.name`.
func hasClass(n *html.Node, name string) bool {
	v, _ := attr(n, "class")
	for _, c := range strings.Fields(v) {
		if strings.EqualFold(c, name) {
			return true
		}
	}
	return false
}

// text is the normalised text of n: its text nodes with every run of whitespace made one space, trimmed (Jsoup text()).
func text(n *html.Node) string {
	var b strings.Builder
	var collect func(*html.Node)
	collect = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// loginForm is `#kc-form-login`, the Keycloak sign-in form.
func (p *page) loginForm() bool {
	return find(p.root, func(n *html.Node) bool {
		id, _ := attr(n, "id")
		return id == "kc-form-login"
	}) != nil
}

// membersReport is `table[summary^=Список потока]`.
func (p *page) membersReport() *html.Node {
	return find(p.root, func(n *html.Node) bool {
		v, ok := attr(n, "summary")
		return is(n, "table") && ok && strings.HasPrefix(strings.ToLower(v), "список потока")
	})
}

// noData is `span.nodatafound`, what APEX renders for an empty report.
func (p *page) noData() bool {
	return find(p.root, func(n *html.Node) bool { return is(n, "span") && hasClass(n, "nodatafound") }) != nil
}

// memberCells is `td[headers=ЧЛВК_ИД]` under the report.
func memberCells(report *html.Node) []*html.Node {
	return findAll(report, func(n *html.Node) bool {
		v, ok := attr(n, "headers")
		return is(n, "td") && ok && strings.EqualFold(strings.TrimSpace(v), "ЧЛВК_ИД")
	})
}

// Only the name column of this ISU number's row. Absence of the name does not invalidate membership.
func memberName(id *html.Node) string {
	if id.Parent == nil || !is(id.Parent, "tr") {
		return ""
	}
	for cell := id.Parent.FirstChild; cell != nil; cell = cell.NextSibling {
		if header, ok := attr(cell, "headers"); ok && is(cell, "td") && strings.EqualFold(strings.TrimSpace(header), "ФИО") {
			return text(cell)
		}
	}
	return ""
}

// linksContaining are the hrefs of `a[href*=part]`.
func (p *page) linksContaining(part string) []string {
	part = strings.ToLower(part)
	var out []string
	for _, n := range findAll(p.root, func(n *html.Node) bool {
		v, ok := attr(n, "href")
		return is(n, "a") && ok && strings.Contains(strings.ToLower(v), part)
	}) {
		v, _ := attr(n, "href")
		out = append(out, v)
	}
	return out
}
