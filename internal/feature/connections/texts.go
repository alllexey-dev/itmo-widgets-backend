package connections

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Scope titles and descriptions in the caller's language (docs/contracts/connections.md#scope-texts): Russian, and
// English for identity and watch scopes; any other language gets Russian.

type scopeText struct{ title, description string }

var russianScopes = map[wire.ConnectionScope]scopeText{
	wire.ConnectionScopeSport:         {"Запись на физкультуру", "Записывается по очередям вместо телефона"},
	wire.ConnectionScopeFriendsRead:   {"Друзья", "Видит список друзей"},
	wire.ConnectionScopeScheduleWrite: {"Расписание для друзей", "Отправляет ваше расписание, чтобы друзья видели его без телефона"},
	wire.ConnectionScopeReviewsRead:   {"Отзывы о преподавателях", "Читает отзывы и их сводки"},
	wire.ConnectionScopeLinksRead:     {"Ссылки предметов", "Читает ссылки и чаты предметов"},
	wire.ConnectionScopeSportQueue:    {"Очереди на физкультуру", "Может вставать в очереди и выходить из них"},
	wire.ConnectionScopeUser:          {"Всё, что видно в приложении", "Кроме входа в ИТМО"},
	wire.ConnectionScopeWatchSchedule: {"Изменения расписания", "Проверяет ваше расписание в Мой ИТМО и сообщает телефону об изменениях"},
	wire.ConnectionScopeWatchMarks:    {"Оценки в Мой ИТМО", "Проверяет баллы и оценки в зачётке и сообщает телефону об изменениях"},
	wire.ConnectionScopeWatchBars:     {"Оценки в БАРС", "Проверяет баллы в БАРС через отдельный доступ к сеансу ИТМО и сообщает телефону об изменениях"},
	wire.ConnectionScopeWatchSheets:   {"Баллы в таблицах", "Проверяет баллы в подключённых таблицах при включённой синхронизации и сообщает телефону об изменениях"},
	wire.ConnectionScopeWatchQR:       {"Изменения пропуска", "Проверяет электронный пропуск и сообщает телефону, когда код изменился"},
}

var englishScopes = map[wire.ConnectionScope]scopeText{
	wire.ConnectionScopeWatchSchedule: {"Schedule changes", "Checks your My ITMO schedule and tells your phone when it changes"},
	wire.ConnectionScopeWatchMarks:    {"My ITMO grades", "Checks record book scores and grades and tells your phone when they change"},
	wire.ConnectionScopeWatchBars:     {"BARS grades", "Uses separately granted ITMO session access to check BARS scores and tell your phone when they change"},
	wire.ConnectionScopeWatchSheets:   {"Sheet scores", "Checks scores in connected sheets while sync is on and tells your phone when they change"},
	wire.ConnectionScopeWatchQR:       {"Pass changes", "Checks your digital pass and tells your phone when the code changes"},
}

var (
	russianIdentity = scopeText{"Имя и номер ИСУ", "Ваши ФИО и номер ИСУ, один раз при подключении"}
	englishIdentity = scopeText{"Name and ISU number", "Your full name and ISU number, once when connecting"}
)

type languageKey struct{}

// withLanguage puts the language of the request's Accept-Language into ctx.
func withLanguage(ctx context.Context, r *http.Request) context.Context {
	return context.WithValue(ctx, languageKey{}, preferredLanguage(r.Header.Get("Accept-Language")))
}

func languageOf(ctx context.Context) string {
	lang, _ := ctx.Value(languageKey{}).(string)
	return lang
}

// preferredLanguage is the primary language subtag of the highest-quality range, the first among equals, as the
// servlet container ranked Accept-Language; empty without one.
func preferredLanguage(header string) string {
	best, bestQ := "", -1.0
	for _, item := range strings.Split(header, ",") {
		parts := strings.Split(item, ";")
		tag := strings.TrimSpace(parts[0])
		if tag == "" {
			continue
		}
		q := 1.0
		for _, p := range parts[1:] {
			name, value, ok := strings.Cut(strings.TrimSpace(p), "=")
			if ok && strings.TrimSpace(name) == "q" {
				parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
				if err != nil {
					parsed = 0
				}
				q = parsed
			}
		}
		if q > 0 && q > bestQ {
			best, bestQ = tag, q
		}
	}
	lang, _, _ := strings.Cut(best, "-")
	return strings.ToLower(lang)
}

func scopeInfo(ctx context.Context, s wire.ConnectionScope) wire.ScopeInfo {
	t := russianScopes[s]
	if en, ok := englishScopes[s]; ok && languageOf(ctx) == "en" {
		t = en
	}
	return wire.ScopeInfo{ID: s, Title: t.title, Description: t.description}
}

func identityText(ctx context.Context) scopeText {
	if languageOf(ctx) == "en" {
		return englishIdentity
	}
	return russianIdentity
}
