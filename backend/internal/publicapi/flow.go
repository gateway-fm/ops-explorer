package publicapi

import (
	"net/http"

	"explorer/internal/api"
	"explorer/internal/txflow"
	"explorer/pkg/log"

	"github.com/go-chi/chi/v5"
)

// handleGetTransactionFlow returns the transaction as ordered plain-language steps,
// built from the indexer's stored data with no trace call. For a transaction whose
// block is pruned from the index, the flow notes that steps may be missing.
func (s *Server) handleGetTransactionFlow(w http.ResponseWriter, r *http.Request) {
	hash, ok := api.NormalizeTxHash(chi.URLParam(r, "hash"))
	if !ok {
		writeError(w, "invalid transaction hash", http.StatusBadRequest)
		return
	}
	flow, err := txflow.Load(r.Context(), s.provider, hash, txflow.Options{Currency: s.flowCurrency()})
	if err != nil {
		if api.IsNotFound(err) {
			writeError(w, "transaction not found", http.StatusNotFound)
			return
		}
		// A provider error can quote internal URLs: log it redacted, never echo it.
		log.Error("transaction flow failed", "error", txflow.RedactedError(err))
		writeError(w, txflow.ErrFlowUnavailable, http.StatusInternalServerError)
		return
	}
	writeJSON(w, flow)
}
