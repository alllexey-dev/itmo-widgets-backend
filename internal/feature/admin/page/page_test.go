package page

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

func TestOf(t *testing.T) {
	for _, bad := range [][2]int{{-1, 20}, {0, 0}, {0, 101}, {0, -5}} {
		if _, err := Of(bad[0], bad[1]); apierr.From(err).Code != apierr.InvalidRequestData || apierr.From(err).Message != "Invalid page" {
			t.Errorf("page %d size %d: %v", bad[0], bad[1], err)
		}
	}
	r, err := Of(3, 100)
	if err != nil || r.Limit() != 100 || r.Offset() != 300 {
		t.Fatalf("%+v %v", r, err)
	}
	got := Result[int](r, nil, 301)
	if got.Items == nil || got.Page != 3 || got.Size != 100 || got.Total != 301 {
		t.Fatalf("%+v", got)
	}
}
