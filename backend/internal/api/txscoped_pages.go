package api

import (
	"errors"
	"net/http"
	"strconv"

	"explorer/internal/types"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ErrBadCursor reports a page cursor the source did not issue.
var ErrBadCursor = errors.New("invalid cursor")

// TxScopedPageParams reads `cursor` and `limit` for one page of a transaction's
// logs, token transfers or internal calls. The page is answered in the shared
// PaginatedResponse envelope (RD-1149): `nextCursor` is set, and `hasMore` is
// true, unless it is the last page. A missing or invalid limit is
// types.TxScopedPageSize; a larger one is capped at types.TxScopedMaxPageSize.
func TxScopedPageParams(r *http.Request) (cursor string, limit int) {
	q := r.URL.Query()
	limit = types.TxScopedPageSize
	if l, err := strconv.Atoi(q.Get("limit")); err == nil && l > 0 {
		limit = min(l, types.TxScopedMaxPageSize)
	}
	return q.Get("cursor"), limit
}

// TxScopedPageStatus is the HTTP status for a failed page read: 400 for a
// cursor the source rejects, 500 otherwise.
func TxScopedPageStatus(err error) int {
	if errors.Is(err, ErrBadCursor) || status.Code(err) == codes.InvalidArgument {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// PageLocally cuts one page out of rows a source returned whole. The cursor is
// the offset of the page's first row.
func PageLocally[T any](rows []T, cursor string, limit int) ([]T, string, error) {
	offset := 0
	if cursor != "" {
		o, err := strconv.Atoi(cursor)
		if err != nil || o < 0 || o > len(rows) {
			return nil, "", ErrBadCursor
		}
		offset = o
	}
	end := min(offset+limit, len(rows))
	next := ""
	if end < len(rows) {
		next = strconv.Itoa(end)
	}
	return rows[offset:end], next, nil
}
