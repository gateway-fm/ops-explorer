package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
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
// request the source rejects (a bad cursor, an indexer InvalidArgument, or a
// 400 from the Open Privacy Suite), 500 otherwise.
func TxScopedPageStatus(err error) int {
	if errors.Is(err, ErrBadCursor) || errors.Is(err, errProviderBadRequest) || status.Code(err) == codes.InvalidArgument {
		return http.StatusBadRequest
	}
	return http.StatusInternalServerError
}

// ErrOnDemandIndexingUnavailable reports that a provider cannot index a block
// on request: the indexer is a separate service (standalone), or OPS reads it.
var ErrOnDemandIndexingUnavailable = errors.New("on-demand indexing is not available")

// ReadErrorStatus extends TxScopedPageStatus to any failed read: 404 when the
// read reached history the indexer has pruned or a resource the source does not
// have, otherwise TxScopedPageStatus (400 for a request the source rejects, 500).
func ReadErrorStatus(err error) int {
	if errors.Is(err, types.ErrHistoryPruned) || errors.Is(err, errProviderNotFound) || status.Code(err) == codes.NotFound {
		return http.StatusNotFound
	}
	return TxScopedPageStatus(err)
}

// ReadErrorAnswer is the status and the fixed client message for a failed read
// of `what` ("block", "transaction", ...). The message never carries the
// source's error text, which can name internal hosts or query details; callers
// log err for a 500.
func ReadErrorAnswer(err error, what string) (int, string) {
	code := ReadErrorStatus(err)
	switch {
	case code == http.StatusBadRequest:
		return code, "invalid request"
	case code == http.StatusNotFound && errors.Is(err, types.ErrHistoryPruned):
		return code, what + " is no longer kept in the explorer's index (older history is pruned)"
	case code == http.StatusNotFound:
		return code, what + " not found"
	}
	return code, "internal error"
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

// LogSafeError drops request URLs from transport errors, since privacy-mode
// paths can name the viewer's addresses. It includes the bounded OPS response
// detail for rejected requests and passes other errors through unchanged.
func LogSafeError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", ue.Op, ue.Err)
	}
	var rejected *providerBadRequestError
	if errors.As(err, &rejected) && len(rejected.detail) > 0 {
		return fmt.Errorf("%w: %s", err, rejected.detail)
	}
	return err
}
