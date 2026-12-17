// Package page is what both halves of the admin module share: the paging of admin lists.
package page

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Request is one validated page request; Page is zero-based.
type Request struct {
	Page int
	Size int
}

// Of validates a page request: 400 invalid_request_data "Invalid page" for a negative page or a size outside
// 1..wire.AdminPageMaxSize (Kotlin AdminPage.request).
func Of(page, size int) (Request, error) {
	if page < 0 || size < 1 || size > wire.AdminPageMaxSize {
		return Request{}, apierr.InvalidRequestDataf("Invalid page")
	}
	return Request{Page: page, Size: size}, nil
}

// Limit is the SQL LIMIT of the request.
func (r Request) Limit() int { return r.Size }

// Offset is the SQL OFFSET of the request; int64 because page * size can pass 32 bits.
func (r Request) Offset() int64 { return int64(r.Page) * int64(r.Size) }

// Result is the page of items for r out of total matching items.
func Result[T any](r Request, items []T, total int64) wire.AdminPage[T] {
	if items == nil {
		items = []T{}
	}
	return wire.AdminPage[T]{Items: items, Page: r.Page, Size: r.Size, Total: total}
}
