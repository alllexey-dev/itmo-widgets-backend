package wire_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestModerationFixtures(t *testing.T) {
	cases := contract.RoundTripHTTP[[]wire.ModerationCase](t, "http/moderation/moderationCases.json")
	decided := contract.RoundTripHTTP[wire.ModerationCase](t, "http/moderation/decide.json")
	contract.RoundTripHTTP[[]wire.UserRestriction](t, "http/moderation/userRestrictions.json")
	contract.RoundTripHTTP[struct{}](t, "http/moderation/revokeRestriction.json")
	contract.RoundTripHTTP[wire.ModerationSettings](t, "http/moderation/moderationSettings.json")
	contract.RoundTripHTTP[wire.ModerationSettings](t, "http/moderation/updateModerationSettings.json")
	contract.RoundTripHTTP[[]wire.ModerationNotice](t, "http/moderation/moderationNotices.json")

	// Both subtypes of ModerationCaseTarget and a deleted target are read, each under its case's target type.
	var links, reviews, deleted int
	for _, c := range append(cases, decided) {
		if c.Target == nil {
			deleted++
			continue
		}
		switch target := c.Target.Target.(type) {
		case wire.SubjectLinkTarget:
			links++
		case wire.TeacherReviewTarget:
			reviews++
		default:
			t.Errorf("case %s: target is %T", c.ID, target)
		}
		if c.Target.Target.TargetType() != c.TargetType {
			t.Errorf("case %s: target type %s in a %s case", c.ID, c.Target.Target.TargetType(), c.TargetType)
		}
	}
	if links == 0 || reviews == 0 || deleted == 0 {
		t.Errorf("the fixtures carry %d link targets, %d review targets and %d deleted targets", links, reviews, deleted)
	}
}

func TestModerationRequests(t *testing.T) {
	decision := contract.Request[wire.ModerationDecisionRequest](t, "requests/ModerationDecisionRequest.json")
	if decision.Restriction == nil || decision.Restriction.Days == nil || *decision.Restriction.Days != 7 {
		t.Errorf("ModerationDecisionRequest: restriction %+v", decision.Restriction)
	}
	contract.Request[wire.ModerationReportRequest](t, "requests/ModerationReportRequest.json")
	settings := contract.Request[wire.ModerationSettings](t, "requests/ModerationSettings.json")
	if len(settings.Policies) != 2 || settings.Policies[wire.ModerationTargetTypeTeacherReview].VoteThreshold != -5 {
		t.Errorf("ModerationSettings: %+v", settings)
	}
}

func TestModerationNoticeFCM(t *testing.T) {
	notice := contract.RoundTripFCM[wire.ModerationNotice](t, "fcm/MODERATION_NOTICE_PAYLOAD.json")
	if notice.FcmType() != "MODERATION_NOTICE_PAYLOAD" || notice.Link == nil || notice.Review != nil {
		t.Errorf("notice: type %s, link %v, review %v", notice.FcmType(), notice.Link, notice.Review)
	}
}

func TestModerationCaseTargetTypeIDIsTheFirstKey(t *testing.T) {
	for _, target := range []wire.ModerationCaseTarget{wire.SubjectLinkTarget{}, wire.TeacherReviewTarget{}} {
		c := wire.ModerationCase{Target: wire.NewModerationCaseTargetBox(target)}
		for name, marshal := range map[string]func(any) ([]byte, error){
			"Marshal": jsonx.Marshal, "MarshalOmitNull": jsonx.MarshalOmitNull,
		} {
			got, err := marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			want := fmt.Sprintf(`"target":{"targetType":"%s","revision":{`, target.TargetType())
			if !strings.Contains(string(got), want) {
				t.Errorf("%s: %s is not in %s", name, want, got)
			}
		}
	}
	got, err := jsonx.Marshal(wire.ModerationCase{Target: wire.NewModerationCaseTargetBox(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `"target":null`) {
		t.Errorf("a deleted target is not null in %s", got)
	}
	if _, err := jsonx.Marshal(wire.ModerationCaseTargetBox{}); err == nil {
		t.Error("a box without a target was written")
	}
}

func TestModerationCaseTargetReading(t *testing.T) {
	target := wire.TeacherReviewTarget{
		Revision: wire.TeacherReviewRevision{Status: wire.ReviewRevisionStatusPending},
		Review: wire.ModeratedTeacherReview{
			Status: wire.TeacherReviewStatusPending, Verification: wire.ReviewVerificationPending,
		},
	}
	written, err := jsonx.Marshal(wire.NewModerationCaseTargetBox(target))
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.TrimPrefix(string(written), `{"targetType":"TEACHER_REVIEW",`)

	// The type id may come anywhere in the object, and a request reader ignores unknown keys.
	var box wire.ModerationCaseTargetBox
	if err := jsonx.Unmarshal([]byte(`{"extra":1,`+strings.TrimSuffix(fields, "}")+`,"targetType":"TEACHER_REVIEW"}`), &box); err != nil {
		t.Fatal(err)
	}
	if _, ok := box.Target.(wire.TeacherReviewTarget); !ok {
		t.Errorf("target is %T", box.Target)
	}
	for _, body := range []string{
		`{` + fields,
		`{"targetType":"OTHER",` + fields,
		`{"targetType":1,` + fields,
		`{"targetType":null,` + fields,
		`[]`,
	} {
		if err := jsonx.Unmarshal([]byte(body), &wire.ModerationCaseTargetBox{}); err == nil {
			t.Errorf("%.60s was read", body)
		}
	}
	if err := jsonx.UnmarshalStrict([]byte(`{"extra":1,"targetType":"TEACHER_REVIEW",`+fields), &wire.ModerationCaseTargetBox{}); err == nil {
		t.Error("an unknown key was read from a fixture")
	}
}

func TestModerationSettingsReading(t *testing.T) {
	var settings wire.ModerationSettings
	if err := jsonx.Unmarshal([]byte(`{"policies":{"TEACHER_REVIEW":{"reportThreshold":7}}}`), &settings); err != nil {
		t.Fatal(err)
	}
	want := wire.ModerationPolicy{
		Premoderation: true, ReportThreshold: 7, VoteThreshold: -3, DailySubmissionLimit: 20, DailyReportLimit: 10,
	}
	if got := settings.Policies[wire.ModerationTargetTypeTeacherReview]; got != want {
		t.Errorf("an absent policy field does not keep its default: %+v", got)
	}
	for _, body := range []string{`{}`, `{"policies":null}`, `{"policies":{"OTHER":{}}}`} {
		if err := jsonx.Unmarshal([]byte(body), &wire.ModerationSettings{}); err == nil {
			t.Errorf("%s was read", body)
		}
	}
}

// The policy numbers and the restriction days are Kotlin Ints: a number outside 32 bits is an invalid body, as Jackson
// refuses it, not a value the store would write.
func TestModerationIntsAreThirtyTwoBits(t *testing.T) {
	for _, body := range []string{
		`{"policies":{"TEACHER_REVIEW":{"reportThreshold":2147483648}}}`,
		`{"policies":{"TEACHER_REVIEW":{"dailyReportLimit":-2147483649}}}`,
	} {
		if err := jsonx.Unmarshal([]byte(body), &wire.ModerationSettings{}); err == nil {
			t.Errorf("%s was read", body)
		}
	}
	var settings wire.ModerationSettings
	if err := jsonx.Unmarshal([]byte(`{"policies":{"TEACHER_REVIEW":{"voteThreshold":-2147483648}}}`), &settings); err != nil {
		t.Errorf("the smallest Int was refused: %v", err)
	}
	var decision wire.ModerationDecisionRequest
	if err := jsonx.Unmarshal([]byte(`{"action":"RESTRICT_USER","restriction":{"capability":"VOTE","days":2147483648}}`), &decision); err == nil {
		t.Error("restriction days over 32 bits were read")
	}
	if err := jsonx.Unmarshal([]byte(`{"action":"RESTRICT_USER","restriction":{"capability":"VOTE","days":2147483647}}`), &decision); err != nil {
		t.Errorf("the largest Int was refused: %v", err)
	}
}
