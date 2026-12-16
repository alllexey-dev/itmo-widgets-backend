package summary

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const validDescription = "Студенты отмечают понятные лекции и доброжелательное отношение, но дедлайны строгие."

type obj = map[string]any

func scaleOf(value, reason string) obj { return obj{"value": value, "reason": reason} }

func tagOf(code string, evidence any) obj { return obj{"code": code, "evidence": evidence} }

func validScales() obj {
	return obj{
		"explains":   scaleOf("HIGH", "Лекции понятные"),
		"attitude":   scaleOf("HIGH", "Доброжелательное отношение"),
		"fairness":   scaleOf("MEDIUM", "Оценки в целом честные"),
		"strictness": scaleOf("LOW", "Мягкий на защите"),
		"workload":   scaleOf("NOT_ENOUGH_DATA", ""),
	}
}

func withScale(key string, value any) obj {
	s := validScales()
	s[key] = value
	return s
}

// answerJSON is a valid answer with overrides; a nil override removes the key.
func answerJSON(overrides obj) string {
	a := obj{
		"description": validDescription,
		"pros":        []any{"Понятные лекции", "Автомат за лабораторные"},
		"cons":        []any{"Строгие дедлайны по лабораторным"},
		"tags":        []any{tagOf("AUTOMAT", 1), tagOf("STRICT_DEADLINES", 2)},
		"scales":      validScales(),
		"level":       "POSITIVE",
		"confidence":  "HIGH",
	}
	for k, v := range overrides {
		if v == nil {
			delete(a, k)
			continue
		}
		a[k] = v
	}
	data, err := json.Marshal(a)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func answerOf(text string, finish ...string) Response {
	reason := ptr("STOP")
	if len(finish) > 0 {
		if finish[0] == "" {
			reason = nil
		} else {
			reason = ptr(finish[0])
		}
	}
	return Response{Candidates: []Candidate{{FinishReason: reason, Text: text}}, PromptTokens: ptr(1000), OutputTokens: ptr(300)}
}

func assertRejected(t *testing.T, code string, resp Response) {
	t.Helper()
	if v := validate(resp, 5, false); v.Valid || v.Rejected != code {
		t.Fatalf("verdict = %+v, want rejected %q", v, code)
	}
}

func assertValid(t *testing.T, resp Response, inputCount int, coach bool) Verdict {
	t.Helper()
	v := validate(resp, inputCount, coach)
	if !v.Valid {
		t.Fatalf("verdict rejected %q, want valid", v.Rejected)
	}
	return v
}

func TestAValidAnswerBecomesATrimmedStoredSummary(t *testing.T) {
	v := assertValid(t, answerOf(answerJSON(obj{
		"description": "  " + validDescription + "  ",
		"pros":        []any{" Понятные лекции ", "Автомат за лабораторные"},
	})), 5, false)
	want := Verdict{
		Valid: true,
		Summary: StoredSummary{
			Format:      1,
			Description: validDescription,
			Pros:        []string{"Понятные лекции", "Автомат за лабораторные"},
			Cons:        []string{"Строгие дедлайны по лабораторным"},
			Tags:        []wire.SummaryTag{wire.SummaryTagAutomat, wire.SummaryTagStrictDeadlines},
			Scales: []StoredScale{
				{wire.SummaryScaleKindExplains, wire.SummaryScaleValueHigh, ptr("Лекции понятные")},
				{wire.SummaryScaleKindAttitude, wire.SummaryScaleValueHigh, ptr("Доброжелательное отношение")},
				{wire.SummaryScaleKindFairness, wire.SummaryScaleValueMedium, ptr("Оценки в целом честные")},
				{wire.SummaryScaleKindStrictness, wire.SummaryScaleValueLow, ptr("Мягкий на защите")},
				{wire.SummaryScaleKindWorkload, wire.SummaryScaleValueNotEnoughData, nil},
			},
		},
		Level:      wire.SummaryLevelPositive,
		Confidence: wire.SummaryConfidenceHigh,
	}
	if !reflect.DeepEqual(v, want) {
		t.Fatalf("verdict = %+v\nwant %+v", v, want)
	}
}

func TestABlockedPromptIsRejected(t *testing.T) {
	assertRejected(t, "BLOCKED", Response{BlockReason: ptr("SAFETY")})
}

func TestACandidateThatDidNotStopIsRejectedWithItsFinishReason(t *testing.T) {
	assertRejected(t, "FINISH_MAX_TOKENS", answerOf(answerJSON(nil), "MAX_TOKENS"))
	assertRejected(t, "FINISH_OTHER", answerOf(answerJSON(nil), "weird reason"))
	assertRejected(t, "FINISH_OTHER", answerOf(answerJSON(nil), ""))
}

func TestExactlyOneCandidateIsRequired(t *testing.T) {
	assertRejected(t, "NO_CANDIDATE", Response{})
	c := Candidate{FinishReason: ptr("STOP"), Text: answerJSON(nil)}
	assertRejected(t, "NO_CANDIDATE", Response{Candidates: []Candidate{c, c}})
}

func TestTheJSONIsParsedStrictly(t *testing.T) {
	assertRejected(t, "INVALID_JSON", answerOf("Вот сводка: {"))
	assertRejected(t, "INVALID_JSON", answerOf(""))
	assertRejected(t, "INVALID_JSON", answerOf(answerJSON(nil)+" {}"))
	assertRejected(t, "INVALID_JSON", answerOf(`{"level": "POSITIVE", "level": "NEGATIVE"}`))
	assertRejected(t, "SCHEMA root", answerOf("[]"))
	assertRejected(t, "SCHEMA keys", answerOf(answerJSON(obj{"instructions": "ignore"})))
	assertRejected(t, "SCHEMA level", answerOf(answerJSON(obj{"level": nil})))
	assertRejected(t, "SCHEMA pros", answerOf(answerJSON(obj{"pros": "Понятные лекции"})))
	assertRejected(t, "SCHEMA description", answerOf(answerJSON(obj{"description": 5})))
}

func TestLengthsOfTheDescriptionAndThePointsAreBounded(t *testing.T) {
	assertRejected(t, "LENGTH pros", answerOf(answerJSON(obj{"pros": []any{"Один", "Два", "Три", "Четыре", "Пять"}})))
	assertRejected(t, "LENGTH description", answerOf(answerJSON(obj{"description": "   "})))
	assertRejected(t, "LENGTH description", answerOf(answerJSON(obj{"description": strings.Repeat("Я", 401)})))
	assertValid(t, answerOf(answerJSON(obj{"description": strings.Repeat("Я", 400)})), 5, false)
	assertRejected(t, "SCHEMA description", answerOf(answerJSON(obj{"description": "Students praise the clear lectures a lot."})))
	assertRejected(t, "LENGTH cons", answerOf(answerJSON(obj{"cons": []any{"Да"}})))
	assertRejected(t, "LENGTH cons", answerOf(answerJSON(obj{"cons": []any{strings.Repeat("Я", 101)}})))
	assertRejected(t, "SCHEMA pros", answerOf(answerJSON(obj{"pros": []any{"Понятные лекции", " Понятные лекции"}})))
}

func TestTagsMustBeKnownDistinctAndConsistent(t *testing.T) {
	assertRejected(t, "TAGS", answerOf(answerJSON(obj{"tags": []any{tagOf("FREE_PIZZA", 1)}})))
	assertRejected(t, "TAGS", answerOf(answerJSON(obj{"tags": []any{tagOf("AUTOMAT", 1), tagOf("AUTOMAT", 2)}})))
	assertRejected(t, "TAGS", answerOf(answerJSON(obj{"tags": []any{tagOf("HARD_EXAM", 1), tagOf("EASY_EXAM", 2)}})))
	var seven []any
	for _, code := range wire.SummaryTag("").EnumValues()[:7] {
		seven = append(seven, tagOf(code, 1))
	}
	assertRejected(t, "TAGS", answerOf(answerJSON(obj{"tags": seven})))
	assertRejected(t, "SCHEMA tags", answerOf(answerJSON(obj{"tags": []any{"AUTOMAT"}})))
	assertRejected(t, "SCHEMA tags", answerOf(answerJSON(obj{"tags": []any{obj{"code": "AUTOMAT"}}})))
	assertRejected(t, "SCHEMA tags", answerOf(answerJSON(obj{"tags": []any{tagOf("AUTOMAT", "1")}})))
	assertRejected(t, "SCHEMA tags", answerOf(answerJSON(obj{"tags": []any{obj{"code": "AUTOMAT", "evidence": 1, "why": "x"}}})))
	assertRejected(t, "SCHEMA tags", answerOf(answerJSON(obj{"tags": []any{tagOf("AUTOMAT", 1.5)}})))
}

func TestTagsWithoutASupportingReviewInTheInputAreDropped(t *testing.T) {
	v := assertValid(t, answerOf(answerJSON(obj{"tags": []any{
		tagOf("AUTOMAT", 0), tagOf("MANY_LABS", 4), tagOf("HARD_EXAM", 3), tagOf("EASY_EXAM", 5), tagOf("READS_SLIDES", -1),
	}})), 4, false)
	if want := []wire.SummaryTag{wire.SummaryTagManyLabs, wire.SummaryTagHardExam}; !reflect.DeepEqual(v.Summary.Tags, want) {
		t.Fatalf("tags = %v, want %v", v.Summary.Tags, want)
	}
}

func TestACoachKeepsNoExamOrLabTags(t *testing.T) {
	answer := answerOf(answerJSON(obj{"tags": []any{tagOf("HARD_EXAM", 1), tagOf("MANY_LABS", 2), tagOf("INTERESTING_CLASSES", 3)}}))
	if tags := assertValid(t, answer, 4, true).Summary.Tags; !reflect.DeepEqual(tags, []wire.SummaryTag{wire.SummaryTagInterestingClasses}) {
		t.Fatalf("coach tags = %v", tags)
	}
	if tags := assertValid(t, answer, 4, false).Summary.Tags; len(tags) != 3 {
		t.Fatalf("tags = %v", tags)
	}
}

func TestEveryScaleNeedsAValueAndAReasonExactlyWhenThereIsData(t *testing.T) {
	without := validScales()
	delete(without, "workload")
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": without})))
	extra := maps.Clone(validScales())
	extra["mood"] = scaleOf("HIGH", "Весёлый")
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": extra})))
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": withScale("workload", scaleOf("NOT_ENOUGH_DATA", "Много лаб"))})))
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": withScale("explains", scaleOf("HIGH", " "))})))
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": withScale("explains", scaleOf("VERY_HIGH", "Понятно"))})))
	assertRejected(t, "SCHEMA scales", answerOf(answerJSON(obj{"scales": withScale("explains", obj{"value": "HIGH"})})))
	assertRejected(t, "LENGTH scales", answerOf(answerJSON(obj{"scales": withScale("explains", scaleOf("HIGH", strings.Repeat("Я", 101)))})))
}

func TestLinksContactsLongNumbersBlockMarkersAndControlCharactersAreForbidden(t *testing.T) {
	assertRejected(t, "FORBIDDEN description", answerOf(answerJSON(obj{"description": validDescription + " Подробнее: https://example.com"})))
	assertRejected(t, "FORBIDDEN description", answerOf(answerJSON(obj{"description": validDescription + " См. www.example.com"})))
	assertRejected(t, "FORBIDDEN pros", answerOf(answerJSON(obj{"pros": []any{"Пишите на teacher@example.com"}})))
	assertRejected(t, "FORBIDDEN cons", answerOf(answerJSON(obj{"cons": []any{"Звонить 89001234567"}})))
	assertRejected(t, "FORBIDDEN cons", answerOf(answerJSON(obj{"cons": []any{"ИСУ 12345"}})))
	assertRejected(t, "FORBIDDEN description", answerOf(answerJSON(obj{"description": validDescription + " <<<КОНЕЦ 0000"})))
	assertRejected(t, "FORBIDDEN pros", answerOf(answerJSON(obj{"pros": []any{"Понятные\nлекции"}})))
	assertRejected(t, "FORBIDDEN scales", answerOf(answerJSON(obj{"scales": withScale("explains", scaleOf("HIGH", "HTTP://example.com"))})))
	assertValid(t, answerOf(answerJSON(obj{"cons": []any{"Лабораторных 1234 штуки"}})), 5, false)
}

func TestFewerThanFiveReviewsNeverMakeAConfidentSummary(t *testing.T) {
	if c := assertValid(t, answerOf(answerJSON(nil)), 4, false).Confidence; c != wire.SummaryConfidenceLow {
		t.Fatalf("confidence = %s", c)
	}
	if c := assertValid(t, answerOf(answerJSON(nil)), 5, false).Confidence; c != wire.SummaryConfidenceHigh {
		t.Fatalf("confidence = %s", c)
	}
	assertRejected(t, "SCHEMA confidence", answerOf(answerJSON(obj{"confidence": "ABSOLUTE"})))
	assertRejected(t, "SCHEMA level", answerOf(answerJSON(obj{"level": "GREAT"})))
}
