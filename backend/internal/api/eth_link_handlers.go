package api

import (
	"net/http"

	"explorer/pkg/log"
)

func (s *Server) handleGetLinkedAddresses(w http.ResponseWriter, r *http.Request) {
	token := s.GetAuthToken(r)
	if token == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}

	result, err := s.privacyClient.GetLinkedAddresses(r.Context(), token)
	if err != nil {
		log.Warn("eth-link: get linked addresses via privacy-proxy failed", "error", err)
		writeError(w, http.StatusBadGateway, "failed to get linked addresses")
		return
	}

	writeJSON(w, result)
}
