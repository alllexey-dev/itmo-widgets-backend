package fake

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// ISU pages for the "taught the author" check of teacher reviews (docs/ops/isu-verification.md) and the ITMO.ID login
// behind them. Only the flows 3205001-3205099 and the cookies starting with "replay-reviews-" are answered here; every
// other request passes on to the other handlers of the same pattern (the flow links of fake/isu_flows.go).
//
// The login runs as in production: ISU's page 1 sends the browser to the ITMO.ID realm, which sees the
// KEYCLOAK_IDENTITY cookie (the client keeps it for the realm only) and either sends it back to ISU with an APEX
// session or, for an expired cookie, shows the Keycloak login form.

// ISU cookies of the review scenarios: a live one and one Keycloak no longer accepts.
const (
	IsuReviewsCookie        = "replay-reviews-live-cookie"
	IsuReviewsExpiredCookie = "replay-reviews-expired-cookie"
	isuReviewsSession       = "3205000001"
	isuReviewsAuthPath      = "/auth/realms/itmo/protocol/openid-connect/auth"
)

// isuReviewsFlow is a canned flow: the teachers of its schedule and its members. Teachers503 makes the schedule
// page fail; NoReport serves a members page without the report; PageSize > 0 splits the members into report pages.
type isuReviewsFlow struct {
	Teachers    []int
	Members     []int
	Teachers503 bool
	NoReport    bool
	PageSize    int
}

// IsuReviewsFlows are the flows of the reviews scenarios (internal/replay/scenarios/reviews_isu.go).
var IsuReviewsFlows = map[int64]isuReviewsFlow{
	3205001: {Teachers: []int{320540, 320541}, Members: []int{320536, 320599}},
	3205002: {Teachers: []int{320540}, Members: nil},
	3205003: {Teachers: nil, Members: []int{320536, 320537}},
	3205004: {Teachers503: true},
	3205005: {Teachers: []int{320542}, NoReport: true},
	3205006: {Teachers: []int{320543}, Members: []int{320590, 320591, 320592, 320593, 320539}, PageSize: 2},
}

var (
	isuReviewsApexPage   = regexp.MustCompile(`^2143:([^:]*)(?::([0-9]*))?`)
	isuReviewsMembersArg = regexp.MustCompile(`:potok,[0-9.]+,([0-9]+),$`)
	isuReviewsSchedArg   = regexp.MustCompile(`:1,([0-9]+),5,2,,TRUE$`)
	isuReviewsRegion     = regexp.MustCompile(`^pg_R_([0-9]+)$`)
)

func init() {
	Handle("isu.ifmo.ru", http.MethodGet, "/pls/apex/f", isuReviewsPage)
	Handle("id.itmo.ru", http.MethodGet, isuReviewsAuthPath, isuReviewsRealm)
}

func isuReviewsHTML(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!DOCTYPE html><html><head><title>ИСУ ИТМО</title></head><body>%s</body></html>", body)
}

// isuReviewsRealm is the ITMO.ID login ISU sends the browser to.
func isuReviewsRealm(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie("KEYCLOAK_IDENTITY")
	if err != nil || !strings.HasPrefix(c.Value, "replay-reviews-") {
		return
	}
	if c.Value == IsuReviewsExpiredCookie {
		isuReviewsHTML(w, http.StatusOK, `<form id="kc-form-login" method="post" action="/auth/realms/itmo/login-actions/authenticate">
<input name="username"><input name="password" type="password"></form>`)
		return
	}
	http.Redirect(w, r, "https://isu.ifmo.ru/pls/apex/f?p=2143:1:"+isuReviewsSession, http.StatusFound)
}

func isuReviewsPage(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("p")
	m := isuReviewsApexPage.FindStringSubmatch(p)
	if m == nil {
		return
	}
	page, session := m[1], m[2]
	switch {
	case page == "1" && session == "":
		// The login: whoever answers first owns it; this one sends the browser to the realm like ISU does.
		http.Redirect(w, r, "https://id.itmo.ru"+isuReviewsAuthPath+"?client_id=isu&response_type=code", http.StatusFound)
	case page == "1" && session == isuReviewsSession:
		isuReviewsHTML(w, http.StatusOK, `<div class="t-Body">Главная</div>`)
	case page == "15" && session == isuReviewsSession:
		isuReviewsSchedule(w, p)
	case page == "GR" && session == isuReviewsSession:
		isuReviewsMembers(w, r, p)
	}
}

func isuReviewsSchedule(w http.ResponseWriter, p string) {
	m := isuReviewsSchedArg.FindStringSubmatch(p)
	if m == nil {
		return
	}
	id, _ := strconv.ParseInt(m[1], 10, 64)
	flow, ok := IsuReviewsFlows[id]
	if !ok {
		return
	}
	if flow.Teachers503 {
		isuReviewsHTML(w, http.StatusServiceUnavailable, "Сервис временно недоступен")
		return
	}
	var b strings.Builder
	b.WriteString(`<table class="schedule">`)
	for _, t := range flow.Teachers {
		fmt.Fprintf(&b, `<tr><td>Пн</td><td><a href="f?p=2143:22:%s::NO::PID:%d">Преподаватель</a></td></tr>`, isuReviewsSession, t)
	}
	b.WriteString(`</table>`)
	isuReviewsHTML(w, http.StatusOK, b.String())
}

// isuReviewsMembers serves the members report. The first request names the flow; a pagination link names the
// region pg_R_<flow> and the first row.
func isuReviewsMembers(w http.ResponseWriter, r *http.Request, p string) {
	var id int64
	first := 1
	if m := isuReviewsMembersArg.FindStringSubmatch(p); m != nil {
		id, _ = strconv.ParseInt(m[1], 10, 64)
	} else {
		parts := strings.Split(p, ":")
		if len(parts) < 4 {
			return
		}
		rm := isuReviewsRegion.FindStringSubmatch(parts[3])
		if rm == nil {
			return
		}
		id, _ = strconv.ParseInt(rm[1], 10, 64)
		first, _ = strconv.Atoi(r.URL.Query().Get("pg_min_row"))
	}
	flow, ok := IsuReviewsFlows[id]
	if !ok || first < 1 {
		return
	}
	if flow.NoReport {
		isuReviewsHTML(w, http.StatusOK, `<div class="t-Region">Поток</div>`)
		return
	}
	if len(flow.Members) == 0 {
		isuReviewsHTML(w, http.StatusOK, `<span class="nodatafound">Нет данных</span>`)
		return
	}
	members := flow.Members
	next := 0
	if flow.PageSize > 0 {
		start := min(first-1, len(members))
		end := min(start+flow.PageSize, len(members))
		if end < len(members) {
			next = end + 1
		}
		members = members[start:end]
	}
	var b strings.Builder
	b.WriteString(`<table summary="Список потока"><tr><th id="ЧЛВК_ИД">ИСУ</th><th id="ФИО">ФИО</th></tr>`)
	for _, isu := range members {
		fmt.Fprintf(&b, `<tr><td headers="ЧЛВК_ИД"> %d </td><td headers="ФИО">Студент</td></tr>`, isu)
	}
	b.WriteString(`</table>`)
	if next > 0 {
		fmt.Fprintf(&b, `<a href="f?p=2143:GR:%s:pg_R_%d:NO&amp;pg_min_row=%d&amp;pg_max_rows=%d&amp;pg_rows_fetched=%d">Далее</a>`,
			isuReviewsSession, id, next, flow.PageSize, flow.PageSize)
	}
	isuReviewsHTML(w, http.StatusOK, b.String())
}
