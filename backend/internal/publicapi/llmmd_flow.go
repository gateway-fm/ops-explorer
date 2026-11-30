package publicapi

import (
	"context"
	"fmt"
	"strings"

	"explorer/internal/txflow"
	"explorer/pkg/log"
)

// mdFlowMaxDepth caps the indentation of nested steps.
const mdFlowMaxDepth = 8

// mdFlow writes the transaction's flow: the same ordered steps as the Flow tab and
// `/api/v1/transactions/{hash}/flow`. Chain-supplied text is escaped like the rest
// of the page. A flow that cannot be built leaves a note instead of failing the page.
func (s *Server) mdFlow(ctx context.Context, d *mdDoc, hash string) {
	d.h2("Flow")
	// Both come from NETWORK_CURRENCY in the binary; tests may set only one.
	currency := s.currency
	if currency == "" {
		currency = strings.TrimSpace(s.site.CurrencySymbol)
	}
	flow, err := txflow.Load(ctx, s.provider, hash, txflow.Options{Currency: currency})
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("llm.md transaction flow failed", "error", log.RedactIdentifiers(err.Error()))
		}
		d.para("The step-by-step flow could not be built just now. The transfers, internal transactions and logs below are complete.")
		return
	}
	d.para(mdText(flow.Summary))
	if len(flow.Steps) == 0 {
		d.para("No steps.")
	}
	for _, st := range flow.Steps {
		indent := strings.Repeat("   ", min(max(st.Depth, 0), mdFlowMaxDepth))
		d.line(fmt.Sprintf("%s%d. %s", indent, st.Index+1, mdText(st.Text)))
	}
	if len(flow.Steps) > 0 {
		d.line("")
	}
	for _, n := range flow.Notes {
		d.para("> " + mdText(n))
	}
}
