package api

import (
	"errors"
	"net/http"
	"regexp"

	"explorer/internal/txflow"
	"explorer/pkg/log"

	"github.com/go-chi/chi/v5"
)

var txHashPattern = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)

// NormalizeTxHash adds a missing 0x prefix and reports whether the result is a
// well-formed transaction hash.
func NormalizeTxHash(hash string) (string, bool) {
	if len(hash) == 64 {
		hash = "0x" + hash
	}
	return hash, txHashPattern.MatchString(hash)
}

// IsNotFound reports whether a provider error means the resource does not exist
// (or, in privacy mode, is outside the caller's visibility).
func IsNotFound(err error) bool {
	return errors.Is(err, errProviderNotFound) || errors.Is(err, txflow.ErrNotFound)
}

// handleGetTransactionFlow returns the transaction as ordered plain-language steps.
// It reads the indexer's stored data through the provider and never triggers a trace
// or an on-demand index of the block. For a transaction whose block is pruned from the
// index, the flow notes that steps may be missing (see txflow.Load).
func (s *Server) handleGetTransactionFlow(w http.ResponseWriter, r *http.Request) {
	hash, ok := NormalizeTxHash(chi.URLParam(r, "hash"))
	if !ok {
		http.Error(w, "invalid transaction hash", http.StatusBadRequest)
		return
	}
	currency := ""
	if s.cfg != nil {
		currency = s.cfg.NetworkCurrency
	}
	flow, err := txflow.Load(r.Context(), s.provider, hash, txflow.Options{Currency: currency})
	if err != nil {
		if IsNotFound(err) {
			http.Error(w, "transaction not found", http.StatusNotFound)
			return
		}
		// In privacy mode a provider error can quote the proxy URL, including
		// the impersonated user and org: log it redacted, never echo it.
		log.Error("transaction flow failed", "error", txflow.RedactedError(err))
		http.Error(w, txflow.ErrFlowUnavailable, http.StatusInternalServerError)
		return
	}
	writeJSON(w, flow)
}
