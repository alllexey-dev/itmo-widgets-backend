package summary

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// StoredFormat versions the JSON shape of teacher_summaries.content.
const StoredFormat = 1

// StoredSummary is the validated summary as stored in teacher_summaries.content.
type StoredSummary struct {
	Format      int               `json:"format"`
	Description string            `json:"description"`
	Pros        []string          `json:"pros"`
	Cons        []string          `json:"cons"`
	Tags        []wire.SummaryTag `json:"tags"`
	// Scales are all five in scaleKinds order.
	Scales []StoredScale `json:"scales"`
}

// SetDefaults: a stored summary without a format is of the first one.
func (s *StoredSummary) SetDefaults() { s.Format = StoredFormat }

// StoredScale: Reason is nil exactly when Value is NOT_ENOUGH_DATA.
type StoredScale struct {
	Kind   wire.SummaryScaleKind  `json:"kind"`
	Value  wire.SummaryScaleValue `json:"value"`
	Reason *string                `json:"reason"`
}

// scaleKinds are the five scales in display order with their keys in the model's answer.
var scaleKinds = []struct {
	kind wire.SummaryScaleKind
	key  string
}{
	{wire.SummaryScaleKindExplains, "explains"},
	{wire.SummaryScaleKindAttitude, "attitude"},
	{wire.SummaryScaleKindFairness, "fairness"},
	{wire.SummaryScaleKindStrictness, "strictness"},
	{wire.SummaryScaleKindWorkload, "workload"},
}

// exclusivePairs are tags that contradict each other; a summary never carries both.
var exclusivePairs = [][2]wire.SummaryTag{
	{wire.SummaryTagStrictDefense, wire.SummaryTagSoftDefense},
	{wire.SummaryTagHardExam, wire.SummaryTagEasyExam},
	{wire.SummaryTagStrictDeadlines, wire.SummaryTagFlexibleDeadlines},
	{wire.SummaryTagAttendanceRequired, wire.SummaryTagAttendanceOptional},
	{wire.SummaryTagClearRequirements, wire.SummaryTagUnclearRequirements},
	{wire.SummaryTagQuickReplies, wire.SummaryTagHardToReach},
}

// Verdict is the validator's answer: Valid with the summary, or Rejected with a fixed code such as `SCHEMA scales`
// that never quotes the model output.
type Verdict struct {
	Valid      bool
	Summary    StoredSummary
	Level      wire.SummaryLevel
	Confidence wire.SummaryConfidence
	Rejected   string
}

const (
	maxPoints = 4
	maxTags   = 6
	maxReason = 100
	// confidentInput: fewer reviews than this never make a confident summary.
	confidentInput = 5
)

var (
	fields         = []string{"description", "pros", "cons", "tags", "scales", "level", "confidence"}
	forbidden      = []string{"http://", "https://", "www.", "@", "<<<", ">>>"}
	fiveDigits     = regexp.MustCompile(`[0-9]{5}`)
	finishReasonRe = regexp.MustCompile(`^[A-Z_]{1,40}$`)
)

type rejection string

// validate checks the model answer against the schema and the content rules; the response schema of Gemini only
// helps. Tags whose evidence does not point at an input review are dropped, not rejected: the model may tag only what
// a review states directly, and clients receive the codes alone. For a coach the academic tags are dropped the same
// way.
func validate(resp Response, inputCount int, coach bool) (v Verdict) {
	defer func() {
		if r := recover(); r != nil {
			code, ok := r.(rejection)
			if !ok {
				panic(r)
			}
			v = Verdict{Rejected: string(code)}
		}
	}()
	return valid(resp, inputCount, coach)
}

func reject(code string) { panic(rejection(code)) }

func valid(resp Response, inputCount int, coach bool) Verdict {
	if resp.BlockReason != nil {
		reject("BLOCKED")
	}
	if len(resp.Candidates) != 1 {
		reject("NO_CANDIDATE")
	}
	c := resp.Candidates[0]
	if c.FinishReason == nil || *c.FinishReason != "STOP" {
		reason := "OTHER"
		if c.FinishReason != nil && finishReasonRe.MatchString(*c.FinishReason) {
			reason = *c.FinishReason
		}
		reject("FINISH_" + reason)
	}
	tree, err := parseTree([]byte(c.Text), true)
	if err != nil {
		reject("INVALID_JSON")
	}
	root, ok := tree.(*object)
	if !ok {
		reject("SCHEMA root")
	}
	for _, k := range root.keys {
		if !slices.Contains(fields, k) {
			reject("SCHEMA keys")
		}
	}
	for _, f := range fields {
		if _, ok := root.get(f); !ok {
			reject("SCHEMA " + f)
		}
	}
	description := text(root.values["description"], "description")
	if n := utf8.RuneCountInString(description); n < 20 || n > 400 {
		reject("LENGTH description")
	}
	if !strings.ContainsFunc(description, func(r rune) bool { return r >= 0x0400 && r <= 0x04ff }) {
		reject("SCHEMA description")
	}
	confidence := enum(root.values["confidence"], "confidence", wire.SummaryConfidence("").EnumValues())
	summary := StoredSummary{Format: StoredFormat, Description: description}
	summary.Pros = points(root.values["pros"], "pros")
	summary.Cons = points(root.values["cons"], "cons")
	for _, t := range tags(root.values["tags"], inputCount) {
		if !(coach && slices.Contains(academicTags, t)) {
			summary.Tags = append(summary.Tags, t)
		}
	}
	if summary.Tags == nil {
		summary.Tags = []wire.SummaryTag{}
	}
	summary.Scales = scales(root.values["scales"])
	level := enum(root.values["level"], "level", wire.SummaryLevel("").EnumValues())
	if inputCount < confidentInput {
		confidence = string(wire.SummaryConfidenceLow)
	}
	return Verdict{Valid: true, Summary: summary, Level: wire.SummaryLevel(level), Confidence: wire.SummaryConfidence(confidence)}
}

func points(node any, field string) []string {
	list, ok := node.([]any)
	if !ok {
		reject("SCHEMA " + field)
	}
	if len(list) > maxPoints {
		reject("LENGTH " + field)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		out = append(out, text(item, field))
	}
	for _, p := range out {
		if n := utf8.RuneCountInString(p); n < 3 || n > 100 {
			reject("LENGTH " + field)
		}
	}
	seen := map[string]bool{}
	for _, p := range out {
		if seen[p] {
			reject("SCHEMA " + field)
		}
		seen[p] = true
	}
	return out
}

func tags(node any, inputCount int) []wire.SummaryTag {
	list, ok := node.([]any)
	if !ok {
		reject("SCHEMA tags")
	}
	if len(list) > maxTags {
		reject("TAGS")
	}
	type tagged struct {
		tag      wire.SummaryTag
		evidence int
	}
	known := wire.SummaryTag("").EnumValues()
	var all []tagged
	for _, item := range list {
		o, ok := item.(*object)
		if !ok || o.size() != 2 {
			reject("SCHEMA tags")
		}
		codeNode, hasCode := o.get("code")
		evidenceNode, hasEvidence := o.get("evidence")
		if !hasCode || !hasEvidence {
			reject("SCHEMA tags")
		}
		code := textOf(codeNode)
		if code == nil {
			reject("SCHEMA tags")
		}
		evidence := intOf(evidenceNode)
		if evidence == nil {
			reject("SCHEMA tags")
		}
		if !slices.Contains(known, *code) {
			reject("TAGS")
		}
		all = append(all, tagged{wire.SummaryTag(*code), *evidence})
	}
	seen := map[wire.SummaryTag]bool{}
	for _, t := range all {
		if seen[t.tag] {
			reject("TAGS")
		}
		seen[t.tag] = true
	}
	var supported []wire.SummaryTag
	for _, t := range all {
		if t.evidence >= 1 && t.evidence <= inputCount {
			supported = append(supported, t.tag)
		}
	}
	for _, pair := range exclusivePairs {
		if slices.Contains(supported, pair[0]) && slices.Contains(supported, pair[1]) {
			reject("TAGS")
		}
	}
	return supported
}

func scales(node any) []StoredScale {
	o, ok := node.(*object)
	if !ok || o.size() != len(scaleKinds) {
		reject("SCHEMA scales")
	}
	values := wire.SummaryScaleValue("").EnumValues()
	out := make([]StoredScale, 0, len(scaleKinds))
	for _, k := range scaleKinds {
		scale, ok := o.values[k.key].(*object)
		if !ok {
			reject("SCHEMA scales")
		}
		_, hasValue := scale.get("value")
		_, hasReason := scale.get("reason")
		if scale.size() != 2 || !hasValue || !hasReason {
			reject("SCHEMA scales")
		}
		value := wire.SummaryScaleValue(enum(scale.values["value"], "scales", values))
		reason := text(scale.values["reason"], "scales")
		if utf8.RuneCountInString(reason) > maxReason {
			reject("LENGTH scales")
		}
		if (reason == "") != (value == wire.SummaryScaleValueNotEnoughData) {
			reject("SCHEMA scales")
		}
		s := StoredScale{Kind: k.kind, Value: value}
		if reason != "" {
			s.Reason = &reason
		}
		out = append(out, s)
	}
	return out
}

// text is a trimmed string without links, contacts, ISU-like numbers, block markers or control characters.
func text(node any, field string) string {
	s := textOf(node)
	if s == nil {
		reject("SCHEMA " + field)
	}
	t := strings.TrimFunc(*s, isKotlinSpace)
	lower := strings.ToLower(t)
	if strings.ContainsFunc(t, isISOControl) || fiveDigits.MatchString(t) {
		reject("FORBIDDEN " + field)
	}
	for _, f := range forbidden {
		if strings.Contains(lower, f) {
			reject("FORBIDDEN " + field)
		}
	}
	return t
}

func enum(node any, field string, values []string) string {
	s := textOf(node)
	if s == nil || !slices.Contains(values, *s) {
		reject("SCHEMA " + field)
	}
	return *s
}
