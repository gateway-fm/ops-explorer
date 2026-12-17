package publicapi

import (
	"context"
	"fmt"
	"strings"

	"explorer/internal/txflow"
)

// mdFlowMaxDepth caps the indentation of nested steps.
const mdFlowMaxDepth = 8

// flowCurrency is the native currency symbol in flow text ("" lets txflow use ETH).
func (s *Server) flowCurrency() string { return strings.TrimSpace(s.site.CurrencySymbol) }

// mdFlow writes the transaction's flow: the same ordered steps as the Flow tab and
// `/api/v1/transactions/{hash}/flow`, built from the lists the page already read.
// Chain-supplied text is escaped like the rest of the page.
func (s *Server) mdFlow(ctx context.Context, d *mdDoc, in txflow.Input) {
	d.h2("Flow")
	flow := txflow.FromData(ctx, s.provider, in, txflow.Options{Currency: s.flowCurrency()})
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
