package fake

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// The Gemini API (docs/ops/ai-summaries.md) for the summary scenario of internal/replay/scenarios/reviews_jobs.go,
// reached through the fake as gemini-proxy. The answer depends only on the prompt, so both sides get the same: a valid
// summary, or for a prompt that holds a marker a rejected answer or a rate limit. A key other than GeminiKey is
// refused as Google does.

// GeminiKey is the made-up API key the scenario stores.
const GeminiKey = "replay-gemini-key-not-a-secret"

// Markers in review texts that choose the answer.
const (
	GeminiInvalidMarker = "ОТВЕТ-НЕВЕРНЫЙ"
	GeminiLimitMarker   = "ОТВЕТ-ЛИМИТ"
)

func init() {
	Handle("generativelanguage.googleapis.com", http.MethodPost, "/v1beta/models/*", geminiAnswer)
}

func geminiError(w http.ResponseWriter, status int, grpc, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	details := []any{}
	if reason != "" {
		details = append(details, map[string]any{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason,
			"domain": "googleapis.com"})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "message": "replay", "status": grpc,
		"details": details}})
}

func geminiAnswer(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, ":generateContent") {
		return
	}
	if r.Header.Get("x-goog-api-key") != GeminiKey {
		geminiError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "API_KEY_INVALID")
		return
	}
	body, _ := io.ReadAll(r.Body)
	prompt := string(body)
	if strings.Contains(prompt, GeminiLimitMarker) {
		geminiError(w, http.StatusTooManyRequests, "RESOURCE_EXHAUSTED", "")
		return
	}
	scale := func(v, reason string) map[string]any { return map[string]any{"value": v, "reason": reason} }
	summary := map[string]any{
		"description": "Преподаватель объясняет понятно и требует знания теории. Мнения о строгости расходятся.",
		"pros":        []string{"Понятные объяснения", "Интересные занятия", "Понятные объяснения"},
		"cons":        []string{"Строгие защиты"},
		"tags": []any{
			map[string]any{"code": "HARD_EXAM", "evidence": 1},
			map[string]any{"code": "INTERESTING_CLASSES", "evidence": 2},
			map[string]any{"code": "MANY_LABS", "evidence": 99},
		},
		"scales": map[string]any{
			"explains":   scale("HIGH", "Объясняет понятно"),
			"attitude":   scale("MEDIUM", "Доброжелателен"),
			"fairness":   scale("HIGH", "Оценивает честно"),
			"strictness": scale("MEDIUM", "Строг на защитах"),
			"workload":   scale("NOT_ENOUGH_DATA", ""),
		},
		"level":      "POSITIVE",
		"confidence": "HIGH",
	}
	if strings.Contains(prompt, GeminiInvalidMarker) {
		summary["description"] = "Подробнее на https://example.invalid о преподавателе и его занятиях."
	}
	text, _ := json.Marshal(summary)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"candidates": []any{map[string]any{
			"content":      map[string]any{"role": "model", "parts": []any{map[string]any{"text": string(text)}}},
			"finishReason": "STOP", "index": 0,
		}},
		"usageMetadata": map[string]any{"promptTokenCount": 1000, "candidatesTokenCount": 200, "totalTokenCount": 1200},
		"modelVersion":  "replay-flash-lite",
	})
}
