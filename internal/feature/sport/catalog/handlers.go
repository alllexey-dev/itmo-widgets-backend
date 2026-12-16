package catalog

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// api is what the routes of SportController call; the golden tests answer it with the contract samples.
type api interface {
	syncLessons(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error
	userBookings(ctx context.Context, viewerID uuid.UUID, ownerISU int) (wire.UserSportBookingsResponse, error)
	friendsBookings(ctx context.Context, viewerID uuid.UUID) (wire.FriendsSportBookingsResponse, error)
}

// routes registers SportController: every route requires an authenticated caller.
func routes(r *httpx.Router, a api) {
	r.Handle("POST /api/sport/sign/sync", func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		var lessonIDs []int64
		if err := httpx.ReadJSON(r, &lessonIDs); err != nil {
			return err
		}
		if err := a.syncLessons(r.Context(), p.UserID, lessonIDs); err != nil {
			return err
		}
		return httpx.OK(w, "Successfully synced")
	})
	r.Handle("GET /api/sport/users/{isu}/bookings", func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		isu, err := httpx.PathInt(r, "isu")
		if err != nil {
			return err
		}
		out, err := a.userBookings(r.Context(), p.UserID, isu)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	})
	r.Handle("GET /api/sport/friends/sport-bookings", func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		out, err := a.friendsBookings(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	})
}
