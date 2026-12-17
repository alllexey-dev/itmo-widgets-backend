package summary

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// PromptVersion is part of every input hash: a new version rebuilds all summaries within the budget.
const PromptVersion = 1

var (
	//go:embed ai/teacher-summary-system.txt
	systemInstruction string
	//go:embed ai/teacher-summary-schema.json
	responseSchema []byte
)

// academicTags never fit a coach of the sport catalog: exam, lab and homework tags.
var academicTags = []wire.SummaryTag{
	wire.SummaryTagAutomat, wire.SummaryTagManyLabs, wire.SummaryTagHeavyHomework, wire.SummaryTagFrequentTests,
	wire.SummaryTagStrictDefense, wire.SummaryTagSoftDefense, wire.SummaryTagHardExam, wire.SummaryTagEasyExam,
	wire.SummaryTagAsksTheory,
}

// coachRule is appended to the instruction for a coach; the validator drops these tags for coaches anyway.
var coachRule = func() string {
	names := make([]string, len(academicTags))
	for i, t := range academicTags {
		names[i] = string(t)
	}
	return "\nПреподаватель ведёт физическую культуру, отзывы о занятиях в спортивных секциях. " +
		"Не ставь теги об экзаменах, лабораторных, защитах, домашних заданиях, контрольных и теории: " +
		strings.Join(names, ", ") + ".\n"
}()

const (
	textLimit    = 3000
	subjectLimit = 200
	labelBytes   = 8
)

var newlines = regexp.MustCompile(`\n{3,}`)

// buildRequest is the request of one summary. Reviews go in as data inside a block whose label is random per request,
// so a review cannot close the block; the teacher's name and ISU never go in.
func buildRequest(input Input) Request {
	label := newLabel()
	var b strings.Builder
	b.WriteString("Отзывов: " + strconv.Itoa(len(input.Reviews)) + ".\n\n")
	b.WriteString("<<<ОТЗЫВЫ " + label + ">>>\n")
	for i, review := range input.Reviews {
		if i > 0 {
			b.WriteString("\n\n")
		}
		var header []string
		if review.Subject != nil {
			if s := cleanText(*review.Subject, subjectLimit); s != "" {
				header = append(header, "Предмет: "+s)
			}
		}
		if review.Date != nil {
			header = append(header, "Дата: "+*review.Date)
		}
		b.WriteString("[" + strconv.Itoa(i+1) + "]")
		if len(header) > 0 {
			b.WriteString(" " + strings.Join(header, " · "))
		}
		b.WriteString("\n" + cleanText(review.Text, textLimit))
	}
	b.WriteString("\n<<<КОНЕЦ " + label + ">>>")
	instruction := systemInstruction
	if input.Coach {
		instruction += coachRule
	}
	return Request{SystemInstruction: instruction, UserText: b.String(), ResponseSchema: json.RawMessage(responseSchema)}
}

// cleanText keeps line breaks only, collapses long runs of them and turns block markers into quotes, then cuts to
// limit code points. Control characters go first, so removing one cannot assemble a marker.
func cleanText(text string, limit int) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	printable := strings.Map(func(r rune) rune {
		if r != '\n' && isISOControl(r) {
			return -1
		}
		return r
	}, text)
	cleaned := newlines.ReplaceAllString(printable, "\n\n")
	cleaned = strings.ReplaceAll(cleaned, "<<<", "«")
	cleaned = strings.ReplaceAll(cleaned, ">>>", "»")
	cleaned = strings.TrimFunc(cleaned, isKotlinSpace)
	return takeRunes(cleaned, limit)
}

// isISOControl is Java's Character.isISOControl: U+0000-U+001F and U+007F-U+009F.
func isISOControl(r rune) bool { return r <= 0x1f || (r >= 0x7f && r <= 0x9f) }

// isKotlinSpace is the whitespace Kotlin's trim drops: Unicode separators and the ASCII controls \t-\r, \x1c-\x1f.
func isKotlinSpace(r rune) bool {
	return r == ' ' || (r >= '\t' && r <= '\r') || (r >= 0x1c && r <= 0x1f) ||
		unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
}

// takeRunes is the prefix of s of at most n code points.
func takeRunes(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

func newLabel() string {
	b := make([]byte, labelBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
