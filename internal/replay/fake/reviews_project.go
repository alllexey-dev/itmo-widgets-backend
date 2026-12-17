package fake

import (
	"encoding/json"
	"net/http"
	"path"
	"strconv"
)

// The Reviews project (docs/ops/reviews-sync.md) for the sync scenario of internal/replay/scenarios/reviews_jobs.go:
// a registry with an ETag, teachers 320555-320558 of the made-up range and one of the project's own teachers without
// ISU. A scenario changes the snapshot with stubs (newer registry, changed teacher), which answer before these.

// ReviewsRegistryETag is the ETag of the canned registry.
const ReviewsRegistryETag = `"replay-registry-1"`

func reviewsComment(id int64, date, text string, subject, source any) map[string]any {
	return map[string]any{"id": id, "date": date, "text": text, "subject": subject, "source": source}
}

// ReviewsTeachers are the canned teachers by id; a listed id missing here answers 404.
var ReviewsTeachers = map[int64]map[string]any{
	320555: {"id": 320555, "name": "Отзывов Тест Первый", "comments": []any{
		reviewsComment(93205551, "12:18 25.01.2025", "  Лекции интересные, на экзамене спрашивает теорию, но честно.  ",
			map[string]any{"title": "Физика", "link": nil}, map[string]any{"title": "Чат потока", "link": "https://example.invalid/chat"}),
		reviewsComment(93205552, "до 2024", "Много лабораторных, сдавать нужно вовремя.\u0000",
			map[string]any{"title": "  ", "link": nil}, map[string]any{"title": "Таблица", "link": "ftp://example.invalid/t"}),
		reviewsComment(93205553, "весной", "Объясняет понятно, отвечает в чате быстро.", nil, nil),
		reviewsComment(93205554, "01:00 01.09.2024", "   ", nil, nil),
		reviewsComment(93205555, "09:30 14.02.2025", "Строгий на защитах, но помогает разобраться.", map[string]any{"title": "Физика"}, nil),
		reviewsComment(93205556, "", "Даёт бонусные баллы за активность на практике.", nil, map[string]any{"title": "", "link": ""}),
	}},
	320556: {"id": 320556, "name": "Отзывов Тест Второй", "comments": []any{
		// The same review as under 320555: it stays with the first teacher.
		reviewsComment(93205551, "12:18 25.01.2025", "Лекции интересные, на экзамене спрашивает теорию, но честно.", nil, nil),
		reviewsComment(93205561, "10:00 10.10.2024", "Практики полезные, задания понятные.", nil, nil),
		reviewsComment(93205562, "до 2023", "Требования ясные с первого занятия.", nil, nil),
		reviewsComment(93205563, "11:11 11.11.2024", "Посещаемость не проверяет.", nil, nil),
	}},
	320558: {"id": 320558, "name": "Отзывов Тест Четвёртый", "comments": []any{
		reviewsComment(93205581, "10:00 01.03.2025", "ОТВЕТ-НЕВЕРНЫЙ: модель ответит со ссылкой.", nil, nil),
		reviewsComment(93205582, "10:00 02.03.2025", "Второй отзыв для порога в три отзыва.", nil, nil),
		reviewsComment(93205583, "10:00 03.03.2025", "Третий отзыв для порога в три отзыва.", nil, nil),
	}},
	12345: {"id": 12345, "name": "Свой Преподаватель", "comments": []any{}},
}

// ReviewsRegistry is the canned registry: both maps, a repeat, an id below the ISU range and one that is gone (320557).
var ReviewsRegistry = map[string]any{
	"original": map[string]any{
		"Отзывов Тест Первый":    320555,
		"Отзывов Тест Второй":    320556,
		"Отзывов Тест Третий":    320557,
		"Свой Преподаватель":     12345,
		"Отзывов Тест Четвёртый": 320558,
	},
	"normalized": map[string]any{
		"отзывов тест первый": 320555,
		"безымянный":          nil,
	},
}

func init() {
	Handle("reviews.work.gd", http.MethodGet, "/registry", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == ReviewsRegistryETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", ReviewsRegistryETag)
		reviewsJSON(w, ReviewsRegistry)
	})
	Handle("reviews.work.gd", http.MethodGet, "/teacher/*", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(path.Base(r.URL.Path), 10, 64)
		t, ok := ReviewsTeachers[id]
		if err != nil || !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"detail":"Not found"}`))
			return
		}
		reviewsJSON(w, t)
	})
}

func reviewsJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
