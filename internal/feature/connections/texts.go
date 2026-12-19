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
	wire.ConnectionScopeWatchSchedule: {"Изменения расписания", "Замечает новые пары, переносы, отмены и смену аудитории"},
	wire.ConnectionScopeWatchMarks:    {"Оценки и баллы", "Этот агент проверяет зачётку и выбранные ячейки. Если выключить проверку, настройки таблиц всё равно синхронизируются с сервером."},
	wire.ConnectionScopeWatchBars:     {"Оценки в БАРС", "Читает баллы через отдельный вход в ITMO.ID"},
	wire.ConnectionScopeWatchQR:       {"Код пропуска", "Просит телефон обновить пропуск, когда меняется QR-код"},
}

var englishScopes = map[wire.ConnectionScope]scopeText{
	wire.ConnectionScopeWatchSchedule: {"Schedule changes", "Checks for new, moved or cancelled classes and room changes"},
	wire.ConnectionScopeWatchMarks:    {"Grades and scores", "This agent checks your grades and selected cells. Shared sheet settings still sync with the server if you turn this off."},
	wire.ConnectionScopeWatchBars:     {"BARS grades", "Reads your scores through a separate ITMO.ID sign-in"},
	wire.ConnectionScopeWatchQR:       {"Pass code", "Asks your phone to refresh the pass when its QR code changes"},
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
