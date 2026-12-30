package users

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
)

// IDTokens verifies an ITMO.ID ID token with the issuer and keys of the access tokens; *auth.Verifier is one.
type IDTokens interface {
	VerifyAndDecode(ctx context.Context, raw string) (*auth.Token, error)
}

// Group upserts race between concurrent sign-ins of students of the same groups: each attempt is its own
// transaction, retried a few times.
const (
	groupUpsertAttempts = 5
	groupUpsertBackoff  = 50 * time.Millisecond
)

// UpdateFromIDToken stores the profile of the caller's ITMO.ID ID token: picture, name parts, email, gender, the day
// and month of the birthdate and the groups. It answers the token's ITMO.ID session id (`sid`) when it carries one.
// A token that does not verify (an expired one, most often) is 400 and one of another ISU 409; only a key set that
// cannot be read is an error of Backend.
func (s *Service) UpdateFromIDToken(ctx context.Context, userID uuid.UUID, raw string) (*string, error) {
	user, err := s.User(ctx, userID)
	if err != nil {
		return nil, err
	}
	// The key set may be fetched over HTTP: verified before any transaction.
	token, err := s.idTokens.VerifyAndDecode(ctx, raw)
	if err != nil {
		if auth.Unavailable(err) || ctx.Err() != nil {
			return nil, err
		}
		s.log.Info("id token refused", "reason", auth.Describe(err))
		return nil, apierr.InvalidRequestDataf("The ID token does not verify")
	}
	if token.ISU == nil {
		return nil, apierr.BusinessRulef("Not found isu in idToken")
	}
	if user.ISU != *token.ISU {
		return nil, apierr.BusinessRulef("User isu didn't match isu in idToken")
	}
	profile := profileOf(token.Claims)
	groups, readable := groupsClaim(token.Claims)
	err = s.db.InTx(ctx, func(ctx context.Context) error {
		if _, err := s.User(ctx, userID); err != nil {
			return err
		}
		if err := s.store.updateProfile(ctx, userID, profile); err != nil {
			return err
		}
		locked, err := s.store.lockByID(ctx, userID)
		if err != nil {
			return err
		}
		if !locked {
			return apierr.NotFoundf("User not found")
		}
		if !readable {
			// An unreadable claim keeps the stored groups; the parser's message may quote personal data.
			s.log.Warn("Groups claim unreadable, stored groups kept")
			return nil
		}
		ids, err := s.upsertGroups(ctx, groups)
		if err != nil {
			return err
		}
		return s.store.setGroups(ctx, userID, ids)
	})
	if err != nil {
		return nil, err
	}
	return claimString(token.Claims, "sid"), nil
}

// upsertGroups writes the claim's faculties, qualifications and groups in transactions of their own, so that a
// conflict with a concurrent sign-in costs a retry, not the caller's transaction.
func (s *Service) upsertGroups(ctx context.Context, groups []idTokenGroup) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, len(groups))
	for i, g := range groups {
		ids[i] = nameUUIDFromBytes([]byte(g.Name))
	}
	if len(groups) == 0 {
		return ids, nil
	}
	var err error
	for attempt := 1; attempt <= groupUpsertAttempts; attempt++ {
		err = s.db.InNewTx(ctx, func(ctx context.Context) error { return s.store.upsertGroups(ctx, groups, ids) })
		if err == nil || attempt == groupUpsertAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(groupUpsertBackoff):
		}
	}
	return ids, err
}

// profileOf is what the ID token sets on the user. A claim of another JSON type than a string counts as absent.
func profileOf(claims map[string]any) profileData {
	p := profileData{
		PictureURL: claimString(claims, "picture"),
		FamilyName: trimmedClaim(claims, "family_name"),
		GivenName:  trimmedClaim(claims, "given_name"),
		Email:      claimString(claims, "email"),
		Gender:     claimString(claims, "gender"),
		Birthday:   birthdayOf(claimString(claims, "birthdate")),
	}
	// ITMO.ID's `name` misses a part and has no fixed order; clients show and abbreviate «Фамилия Имя».
	if p.FamilyName != nil && p.GivenName != nil {
		name := *p.FamilyName + " " + *p.GivenName
		p.Name = &name
	} else {
		p.Name = claimString(claims, "name")
	}
	return p
}

func claimString(claims map[string]any, name string) *string {
	if v, ok := claims[name].(string); ok {
		return &v
	}
	return nil
}

func trimmedClaim(claims map[string]any, name string) *string {
	v := claimString(claims, name)
	if v == nil {
		return nil
	}
	t := strings.TrimSpace(*v)
	if t == "" {
		return nil
	}
	return &t
}

var birthdate = regexp.MustCompile(`^[0-9]{4}-([0-9]{2})-([0-9]{2})$`)

// birthdayOf is the `MM-DD` of ITMO.ID's `birthdate` (`YYYY-MM-DD`); the year is dropped here and never stored. Nil
// for anything that is not a calendar day; 29 February is a day whatever the year says.
func birthdayOf(value *string) *string {
	if value == nil {
		return nil
	}
	m := birthdate.FindStringSubmatch(strings.TrimSpace(*value))
	if m == nil {
		return nil
	}
	month, _ := strconv.Atoi(m[1])
	day, _ := strconv.Atoi(m[2])
	if month < 1 || month > 12 || day < 1 {
		return nil
	}
	// 2004 is a leap year: the longest each month can be.
	if day > time.Date(2004, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return nil
	}
	out := m[1] + "-" + m[2]
	return &out
}

// rawGroup is one element of the groups claim as ITMO.ID writes it.
type rawGroup struct {
	Qualification *struct {
		Code *json.Number `json:"code"`
		Name *string      `json:"name"`
	} `json:"qualification"`
	Name    *string      `json:"name"`
	Course  *json.Number `json:"course"`
	Faculty *struct {
		Name      *string      `json:"name"`
		ShortName *string      `json:"short_name"`
		ID        *json.Number `json:"id"`
	} `json:"faculty"`
}

// groupsClaim reads the groups claim. A token without the claim has no groups (the stored ones are cleared); a claim
// that is not a list of complete groups is unreadable (false), and the stored groups stay.
func groupsClaim(claims map[string]any) ([]idTokenGroup, bool) {
	value, present := claims["groups"]
	if !present {
		return []idTokenGroup{}, true
	}
	raw, err := json.Marshal(value)
	if err != nil || bytes.Equal(raw, []byte("null")) {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var items []rawGroup
	if err := dec.Decode(&items); err != nil {
		return nil, false
	}
	out := make([]idTokenGroup, 0, len(items))
	for _, item := range items {
		g, ok := item.complete()
		if !ok {
			return nil, false
		}
		out = append(out, g)
	}
	return out, true
}

func (r rawGroup) complete() (idTokenGroup, bool) {
	if r.Qualification == nil || r.Faculty == nil || r.Name == nil || r.Qualification.Name == nil ||
		r.Faculty.Name == nil || r.Faculty.ShortName == nil {
		return idTokenGroup{}, false
	}
	code, ok1 := integer(r.Qualification.Code, 64)
	course, ok2 := integer(r.Course, 32)
	faculty, ok3 := integer(r.Faculty.ID, 64)
	if !ok1 || !ok2 || !ok3 {
		return idTokenGroup{}, false
	}
	return idTokenGroup{
		Name:              *r.Name,
		Course:            int(course),
		FacultyID:         faculty,
		FacultyName:       *r.Faculty.Name,
		FacultyShortName:  *r.Faculty.ShortName,
		QualificationCode: code,
		QualificationName: *r.Qualification.Name,
	}, true
}

func integer(n *json.Number, bits int) (int64, bool) {
	if n == nil {
		return 0, false
	}
	v, err := strconv.ParseInt(n.String(), 10, bits)
	return v, err == nil
}

// nameUUIDFromBytes is Java's UUID.nameUUIDFromBytes: the MD5 of the bytes with the version 3 and IETF variant bits.
// A group's id is this of its name, so every sign-in of the group's students upserts the same row.
func nameUUIDFromBytes(b []byte) uuid.UUID {
	sum := md5.Sum(b)
	sum[6] = sum[6]&0x0f | 0x30
	sum[8] = sum[8]&0x3f | 0x80
	return uuid.UUID(sum)
}
