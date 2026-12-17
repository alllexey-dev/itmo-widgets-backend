package apierr_test

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

func TestBodyIsCompactInKotlinFieldOrder(t *testing.T) {
	got := string(apierr.Body("Authentication required", apierr.Unauthorized))
	want := `{"success":false,"data":null,"error":{"message":"Authentication required","code":"unauthorized"}}`
	if got != want {
		t.Fatalf("got %s", got)
	}
}

func TestErrorFixturesRoundTrip(t *testing.T) {
	for _, file := range []string{"errors/unauthorized.json", "errors/reauth_required.json", "errors/not_enrolled.json", "errors/client_session.json"} {
		contract.RoundTrip[apierr.Response[*struct{}]](t, file)
	}
}

func TestSuccessEnvelope(t *testing.T) {
	got, _ := jsonx.Marshal(apierr.Response[struct{}]{Success: true})
	if string(got) != `{"success":true,"data":{},"error":null}` {
		t.Fatalf("got %s", got)
	}
}

func TestTwentyCodes(t *testing.T) {
	seen := map[apierr.Code]bool{}
	for _, c := range apierr.Codes {
		seen[c] = true
	}
	if len(seen) != 20 {
		t.Fatalf("%d codes", len(seen))
	}
}

func TestFromMapsErrors(t *testing.T) {
	unique := func(constraint string) error {
		return fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505", ConstraintName: constraint})
	}
	cases := []struct {
		err    error
		status int
		code   apierr.Code
		msg    string
	}{
		{apierr.NotFoundf("User %d not found", 1), 404, apierr.NotFound, "User 1 not found"},
		{fmt.Errorf("wrapped: %w", apierr.BusinessRulef("no")), 409, apierr.BusinessRule, "no"},
		{apierr.RestrictedBy("POST_LINKS", nil, "Restricted"), 403, apierr.Restricted, "Restricted"},
		{&jsonx.Error{Msg: "x"}, 400, apierr.InvalidRequest, "Invalid request body"},
		{unique("uq_friendships_pair"), 409, apierr.Conflict, "Resource already exists"},
		{unique("uq_something_else"), 500, apierr.InternalServerError, "An internal server error occurred"},
		{errors.New("boom"), 500, apierr.InternalServerError, "An internal server error occurred"},
		{apierr.Unhandled(404), 404, apierr.NotFound, "Request could not be handled"},
		{apierr.Unhandled(405), 405, apierr.InvalidRequest, "Request could not be handled"},
	}
	for _, c := range cases {
		e := apierr.From(c.err)
		if e.Status != c.status || e.Code != c.code || e.Message != c.msg {
			t.Errorf("%v: got %d %s %q", c.err, e.Status, e.Code, e.Message)
		}
	}
}

func TestDescribeCarriesNoMessage(t *testing.T) {
	err := fmt.Errorf("secret detail: %w", &pgconn.PgError{Code: "23505", ConstraintName: "uq_users_isu", Message: "Key (isu)=(123) exists"})
	got := apierr.Describe(err)
	if got != "*fmt.wrapError sqlState=23505 constraint=uq_users_isu" {
		t.Fatalf("got %q", got)
	}
}

func TestWriters(t *testing.T) {
	rec := httptest.NewRecorder()
	apierr.WriteFilter(rec, apierr.New(http.StatusUnauthorized, apierr.Unauthorized, "Authentication required"))
	if rec.Code != 401 || rec.Header().Get("Content-Type") != "application/json;charset=UTF-8" {
		t.Fatalf("got %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if err := contract.Equal(contract.Read(t, "errors/unauthorized.json"), rec.Body.Bytes()); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	apierr.Write(rec, apierr.Internal())
	if rec.Header().Get("Content-Type") != "application/json" {
		t.Fatal(rec.Header().Get("Content-Type"))
	}
}
