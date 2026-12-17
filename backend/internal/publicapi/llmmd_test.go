package publicapi

// Contract under test: the `/llm.md` Markdown pages. Each page type renders a
// golden file from fixed provider data (regenerate with
// `go test ./internal/publicapi -run TestLLMMD -update` and review the diff);
// the status codes, content type, escaping of chain-supplied text, link
// origin and rate limiting are asserted directly.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"explorer/internal/api"
	"explorer/internal/api/cache"
	"explorer/internal/txflow"
	"explorer/internal/types"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var updateGolden = flag.Bool("update", false, "rewrite golden files")

const (
	mdAddrA  = "0x1111111111111111111111111111111111111111"
	mdAddrB  = "0x2222222222222222222222222222222222222222"
	mdToken  = "0x3333333333333333333333333333333333333333"
	mdTxHash = "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	mdBlkHsh = "0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func sp(s string) *string { return &s }
func up(v uint64) *uint64 { return &v }

// mdProvider serves one small, fixed chain. Unknown keys return nil (not found).
type mdProvider struct {
	api.DataProvider
	fail        error             // when set, every read fails with it
	statsErr    error             // GetChainStats fails
	statsHang   bool              // GetChainStats waits until its context ends
	statsBlock  chan struct{}     // when set, GetChainStats ignores its context and waits for this to close
	logsErr     error             // returned with the rows by GetAllLogsByTransaction
	stats       *types.ChainStats // GetChainStats answer; nil means the default totals
	contractErr error             // GetContract fails
	blockTxs    int               // block header transaction count; 0 means 1
	holderTotal int64             // token holder total; 0 means 1

	transferOffsets []int // offsets GetTransfersByToken was called with

	tokenCalls atomic.Int32 // GetToken calls
}

func (p *mdProvider) block() *types.Block {
	return &types.Block{
		Number: 120, Hash: mdBlkHsh, ParentHash: "0xcccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		Timestamp: 1764248400, GasUsed: 50000, GasLimit: 100000, BaseFeePerGas: up(100000000),
		TransactionCount: max(p.blockTxs, 1), Size: 812, Difficulty: "1", TotalDifficulty: "121", Nonce: "0x0000000000000000",
		Miner: mdAddrB, ExtraData: "0x", StateRoot: "0x01", TransactionsRoot: "0x02", ReceiptsRoot: "0x03",
	}
}

func (p *mdProvider) tx() *types.Transaction {
	return &types.Transaction{
		Hash: mdTxHash, BlockNumber: 120, BlockTimestamp: 1764248400, TxIndex: 0,
		From: mdAddrA, To: sp(mdToken), Value: "1500000000000000000",
		GasUsed: 21000, GasPrice: 2000000000, GasLimit: up(42000), MaxFeePerGas: up(3000000000),
		MaxPriorityFeePerGas: up(1000000000), Nonce: up(7), TxType: 2,
		InputData: "0xa9059cbb0000000000000000000000002222222222222222222222222222222222222222", Status: 1,
		TxCategories: []string{types.TxCategoryContractCall, types.TxCategoryTokenTransfer},
	}
}

func (p *mdProvider) token() *types.Token {
	return &types.Token{
		Address: mdToken, Symbol: "TST|X", Name: sp("Test [Token](http://evil.example) *bold*"), Decimals: 6,
		TokenType: "ERC20", TotalSupply: sp("10000000"), HolderCount: 2, TransferCount: 3,
		BlockNumber: 100, CreationTx: sp(mdTxHash),
	}
}

func (p *mdProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	if p.statsBlock != nil {
		<-p.statsBlock
	}
	if p.statsHang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if p.fail != nil {
		return nil, p.fail
	}
	if p.statsErr != nil {
		return nil, p.statsErr
	}
	if p.stats != nil {
		return p.stats, nil
	}
	return &types.ChainStats{TotalBlocks: 121, TotalTransactions: 3000, TotalAddresses: 40, AvgBlockTime: 0.25}, nil
}
func (p *mdProvider) GetBlocks(context.Context, int, *uint64) ([]types.Block, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	return []types.Block{*p.block()}, nil
}
func (p *mdProvider) GetBlock(_ context.Context, n uint64) (*types.Block, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	if n != 120 {
		return nil, nil
	}
	return p.block(), nil
}
func (p *mdProvider) GetBlockByHash(_ context.Context, h string) (*types.Block, error) {
	if h != mdBlkHsh {
		return nil, nil
	}
	return p.block(), nil
}
func (p *mdProvider) GetTransactionsByBlock(context.Context, uint64) ([]types.Transaction, error) {
	return []types.Transaction{*p.tx()}, nil
}
func (p *mdProvider) GetTransactionsWithCategories(context.Context, int, *uint64) ([]types.Transaction, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	return []types.Transaction{*p.tx()}, nil
}
func (p *mdProvider) GetTransactionsPaginatedWithCategories(_ context.Context, page, size int) ([]types.Transaction, int64, error) {
	return []types.Transaction{*p.tx()}, 60, nil
}
func (p *mdProvider) GetTransactionWithCategories(_ context.Context, h string) (*types.Transaction, error) {
	if p.fail != nil {
		return nil, p.fail
	}
	if h != mdTxHash {
		return nil, nil
	}
	return p.tx(), nil
}

func (p *mdProvider) GetAllTransfersByTransaction(context.Context, string) ([]types.TokenTransfer, error) {
	return []types.TokenTransfer{{TxHash: mdTxHash, TokenAddress: mdToken, From: mdAddrA, To: mdAddrB, Value: "2500000", BlockNumber: 120, TokenType: "ERC20"}}, nil
}
func (p *mdProvider) GetAllInternalTransactionsByTx(context.Context, string) ([]types.InternalTransaction, error) {
	return []types.InternalTransaction{{TxHash: mdTxHash, From: mdToken, To: sp(mdAddrB), Value: "0", CallType: "call"}}, nil
}
func (p *mdProvider) GetAllLogsByTransaction(context.Context, string) ([]types.Log, error) {
	return []types.Log{{TxHash: mdTxHash, LogIndex: 0, Address: mdToken,
		Topic0: sp("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"), Data: "0x2625a0"}}, p.logsErr
}
func (p *mdProvider) GetAddressStats(_ context.Context, a string) (*types.AddressStats, error) {
	// As the indexer maps it: TokenTransferCount carries the distinct-token
	// count and InternalTxCount is never set.
	return &types.AddressStats{Address: a, TxCount: 5, TokenTransferCount: 2}, nil
}
func (p *mdProvider) GetBalance(context.Context, string) (*types.JSONString, error) {
	v := types.JSONString("2000000000000000000")
	return &v, nil
}
func (p *mdProvider) GetCode(_ context.Context, a string) ([]byte, error) {
	if a == mdToken {
		return []byte{0x60, 0x80}, nil
	}
	return nil, nil
}
func (p *mdProvider) GetTokenBalances(context.Context, string) ([]types.Balance, error) {
	return []types.Balance{
		{TokenAddress: mdToken, Balance: "2500000"},
		{TokenAddress: mdAddrB, Balance: "0"},
	}, nil
}
func (p *mdProvider) GetTransactionsByAddress(_ context.Context, _ string, _ int, cursor string, _ *uint64) ([]types.Transaction, string, error) {
	if cursor != "" {
		return nil, "", nil
	}
	return []types.Transaction{*p.tx()}, "c2", nil
}
func (p *mdProvider) GetToken(_ context.Context, a string) (*types.Token, error) {
	p.tokenCalls.Add(1)
	if a != mdToken {
		return nil, nil
	}
	return p.token(), nil
}
func (p *mdProvider) GetContract(_ context.Context, a string) (*types.Contract, error) {
	if p.contractErr != nil {
		return nil, p.contractErr
	}
	if a != mdToken {
		return nil, nil
	}
	return &types.Contract{
		Address: mdToken, Bytecode: "0x6080", Creator: mdAddrA, CreationTx: mdTxHash, BlockNumber: 100,
		IsVerified: true, ContractName: sp("TestToken"), CompilerVersion: sp("v0.8.30+commit.73712a01"),
		OptimizationUsed: func() *bool { b := true; return &b }(), OptimizationRuns: func() *int { n := 200; return &n }(),
		EVMVersion: sp("cancun"), LicenseType: sp("MIT"),
		SourceCode: sp("contract TestToken {\n    // a ``` fence inside source must not close the block\n}\n\n"),
		ABI:        json.RawMessage(`[{"type":"function","name":"transfer","inputs":[{"type":"address"},{"type":"uint256"}]}, {"type":"event","name":"Transfer","inputs":[{"type":"address"},{"type":"address"},{"type":"uint256"}]}]`),
	}, nil
}
func (p *mdProvider) GetTokens(context.Context, int, int, string, string) ([]types.Token, int64, error) {
	return []types.Token{*p.token()}, 1, nil
}
func (p *mdProvider) GetTokenHolders(context.Context, string, int, int) ([]types.TokenHolder, int64, error) {
	// Percentage stays 0, as the indexer leaves it.
	return []types.TokenHolder{{Address: mdAddrB, Balance: "2500000"}}, max(p.holderTotal, 1), nil
}
func (p *mdProvider) GetTransfersByToken(_ context.Context, _ string, _ int, offset int) ([]types.TokenTransfer, int64, error) {
	p.transferOffsets = append(p.transferOffsets, offset)
	return []types.TokenTransfer{{TxHash: mdTxHash, TokenAddress: mdToken, From: mdAddrA, To: mdAddrB, Value: "2500000", BlockNumber: 120, TokenType: "ERC20"}}, 1, nil
}
func (p *mdProvider) GetDailyStats(context.Context, time.Time, time.Time) ([]types.DailyStats, error) {
	// Only the fields the indexer fills in.
	return []types.DailyStats{
		{Date: "2026-11-25", TotalTransactions: 900, TotalBlocks: 340000, TotalGasUsed: 18900000, AvgGasPrice: 42000000000000, ActiveAddresses: 12, NewAddresses: 2},
		{Date: "2026-11-26", TotalTransactions: 1000, TotalBlocks: 345600, TotalGasUsed: 21000000, AvgGasPrice: 42000000000000, ActiveAddresses: 15, NewAddresses: 3},
	}, nil
}
func (p *mdProvider) GetTransfersByAddress(_ context.Context, _ string, _ int, cursor string, _ *uint64) ([]types.TokenTransfer, string, error) {
	if cursor == "bad" {
		return nil, "", status.Error(codes.InvalidArgument, "invalid cursor")
	}
	return []types.TokenTransfer{{TxHash: mdTxHash, TokenAddress: mdToken, From: mdAddrA, To: mdAddrB, Value: "2500000", BlockNumber: 120, TokenType: "ERC20"}}, "t2", nil
}

// Like the indexer: the offset is ignored and the "total" is the row count.
func (p *mdProvider) GetInternalTransactionsByAddress(context.Context, string, int, int) ([]types.InternalTransaction, int64, error) {
	return []types.InternalTransaction{{TxHash: mdTxHash, BlockNumber: 120, From: mdToken, To: sp(mdAddrA), Value: "1000", CallType: "call"}}, 1, nil
}
func (p *mdProvider) GetLogsByAddress(context.Context, string, int, int) ([]types.Log, int64, error) {
	return []types.Log{{TxHash: mdTxHash, LogIndex: 0, Address: mdToken, BlockNumber: 120,
		Topic0: sp("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"), Data: "0x2625a0"}}, 1, nil
}
func (p *mdProvider) GetGasPrices(context.Context, int) (*uint64, *uint64, *uint64, *uint64, error) {
	return up(100000000), up(150000000), up(200000000), up(100000000), nil
}

func mdServer(p api.DataProvider, limit int) *Server {
	s := NewServer(p, nil, nil, 0, limit, time.Minute)
	s.SetAgentEndpoints(true)
	s.SetSiteInfo(SiteInfo{NetworkName: "Example Testnet", CurrencySymbol: "tEX", PublicURL: "https://explorer.example/"})
	return s
}

func mdGet(s *Server, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "203.0.113.50:1"
	w := httptest.NewRecorder()
	s.router.ServeHTTP(w, req)
	return w
}

func checkGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "llmmd", name+".md")
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with -update)", path, err)
	}
	if string(want) != got {
		t.Errorf("%s differs from golden file:\n--- got ---\n%s", name, got)
	}
}

func TestLLMMD_Pages(t *testing.T) {
	s := mdServer(&mdProvider{}, 100000)
	pages := map[string]string{
		"home":           "/llm.md",
		"blocks":         "/blocks/llm.md",
		"block":          "/block/120/llm.md",
		"block_hash":     "/block/" + mdBlkHsh + "/llm.md",
		"transactions":   "/transactions/llm.md",
		"tx":             "/tx/" + mdTxHash + "/llm.md",
		"wallet":         "/address/" + mdAddrA + "/llm.md",
		"contract":       "/address/" + mdToken + "/llm.md",
		"contract_tab":   "/address/" + mdToken + "/llm.md?tab=contract",
		"addr_transfers": "/address/" + mdAddrA + "/llm.md?tab=transfers",
		"addr_internal":  "/address/" + mdAddrA + "/llm.md?tab=internal",
		"addr_logs":      "/address/" + mdAddrA + "/llm.md?tab=logs",
		"tokens":         "/tokens/llm.md",
		"token":          "/token/" + mdToken + "/llm.md",
		"stats":          "/stats/llm.md",
		"llms_txt":       "/llms.txt",
	}
	for name, path := range pages {
		t.Run(name, func(t *testing.T) {
			w := mdGet(s, path)
			if w.Code != http.StatusOK {
				t.Fatalf("GET %s: status %d, body %s", path, w.Code, w.Body)
			}
			ct := w.Header().Get("Content-Type")
			if name == "llms_txt" {
				if !strings.HasPrefix(ct, "text/plain") {
					t.Errorf("content type %q", ct)
				}
			} else if ct != "text/markdown; charset=utf-8" {
				t.Errorf("content type %q", ct)
			}
			checkGolden(t, name, w.Body.String())
		})
	}
}

func TestLLMMD_StatusCodes(t *testing.T) {
	s := mdServer(&mdProvider{}, 100000)
	cases := []struct {
		path   string
		status int
		want   string
	}{
		{"/nope/llm.md", 404, "# Not found"},
		{"/tx/llm.md", 404, "# Not found"},
		{"/tx/0x" + strings.Repeat("e", 64) + "/llm.md", 404, "No transaction"},
		{"/tx/0x123/llm.md", 400, "# Bad request"},
		{"/tx/0x" + strings.Repeat("A", 64) + "/llm.md", 200, "# Transaction " + mdTxHash},
		{"/block/999/llm.md", 404, "No block 999"},
		{"/block/abc/llm.md", 400, "# Bad request"},
		{"/address/0xnothex/llm.md", 400, "# Bad request"},
		{"/token/" + mdAddrA + "/llm.md", 404, "No token at"},
		{"/address/" + mdAddrA + "/llm.md?tab=contract", 404, "No contract at"},
		{"/address/" + mdAddrA + "/llm.md?tab=coin-history", 400, "no Markdown version"},
		{"/address/" + mdAddrA + "/llm.md?tab=transfers&cursor=bad", 400, "A query parameter is not valid"},
		{"/nope/llms.txt", 404, "# Not found"},
		{"/tokens/llm.md?page=abc", 400, "`page` must be"},
		{"/transactions/llm.md?page=0", 400, "`page` must be"},
		{"/token/" + mdToken + "/llm.md?page=-1", 400, "`page` must be"},
	}
	for _, c := range cases {
		w := mdGet(s, c.path)
		if w.Code != c.status {
			t.Errorf("GET %s: status %d, want %d", c.path, w.Code, c.status)
		}
		if ct := w.Header().Get("Content-Type"); ct != "text/markdown; charset=utf-8" {
			t.Errorf("GET %s: content type %q", c.path, ct)
		}
		if !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("GET %s: body lacks %q:\n%s", c.path, c.want, w.Body)
		}
	}
	// Non-Markdown unknown paths keep the plain 404, .md files included.
	for _, path := range []string{"/nope", "/api/v1/README.md"} {
		if w := mdGet(s, path); w.Code != 404 || strings.Contains(w.Header().Get("Content-Type"), "markdown") {
			t.Errorf("%s: status %d, type %q", path, w.Code, w.Header().Get("Content-Type"))
		}
	}
}

func TestLLMMD_SourceFailureIsNotEchoed(t *testing.T) {
	s := mdServer(&mdProvider{fail: errors.New("dial tcp 10.0.0.7:50051: connection refused")}, 100000)
	for _, path := range []string{"/llm.md", "/tx/" + mdTxHash + "/llm.md", "/blocks/llm.md"} {
		w := mdGet(s, path)
		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s: status %d, want 503", path, w.Code)
		}
		if strings.Contains(w.Body.String(), "10.0.0.7") {
			t.Errorf("GET %s leaks the data-source error:\n%s", path, w.Body)
		}
	}
}

func TestLLMMD_EscapesChainText(t *testing.T) {
	s := mdServer(&mdProvider{}, 100000)
	body := mdGet(s, "/token/"+mdToken+"/llm.md").Body.String()
	if strings.Contains(body, "[Token](http://evil.example)") {
		t.Errorf("token name rendered as a live link:\n%s", body)
	}
	if !strings.Contains(body, `Test \[Token\](http://evil.example) \*bold\* (TST\|X)`) {
		t.Errorf("token name not escaped as expected:\n%s", body)
	}
	src := mdGet(s, "/address/"+mdToken+"/llm.md?tab=contract").Body.String()
	if !strings.Contains(src, "````solidity\n") {
		t.Errorf("source fence not lengthened past the ``` inside the source:\n%s", src)
	}
}

func TestLLMMD_RateLimited(t *testing.T) {
	s := mdServer(&mdProvider{}, 1)
	if w := mdGet(s, "/llms.txt"); w.Code != 200 {
		t.Fatalf("first request: %d", w.Code)
	}
	w := mdGet(s, "/tx/"+mdTxHash+"/llm.md")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second request: %d, want 429 (shared public-API limit)", w.Code)
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("429 without Retry-After")
	}
}

func TestLLMMD_BaseURL(t *testing.T) {
	s := NewServer(&mdProvider{}, nil, nil, 0, 100000, time.Minute)
	cases := []struct {
		host, proto, want string
	}{
		{"explorer.example", "https", "https://explorer.example"},
		{"explorer.example:8080", "", "http://explorer.example:8080"},
		{"explorer.example", "https, http", "https://explorer.example"},
		{"evil.example)[x](y", "https", ""},
		{"explorer.example", "javascript", "http://explorer.example"},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/llm.md", nil)
		r.Host = c.host
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		if got := s.baseURL(r); got != c.want {
			t.Errorf("host %q proto %q: got %q, want %q", c.host, c.proto, got, c.want)
		}
	}
}

func TestFormatUnits(t *testing.T) {
	cases := []struct {
		raw  string
		dec  int
		want string
	}{
		{"1500000000000000000", 18, "1.5"},
		{"1", 18, "0.000000000000000001"},
		{"0", 18, "0"},
		{"1000000", 6, "1"},
		{"0x10", 0, "16"},
		{"-25", 1, "-2.5"},
		{"not a number", 18, "not a number"},
	}
	for _, c := range cases {
		if got := formatUnits(c.raw, c.dec); got != c.want {
			t.Errorf("formatUnits(%q, %d) = %q, want %q", c.raw, c.dec, got, c.want)
		}
	}
}

// Missing data is reported as missing, never as zeros or "not verified".
func TestLLMMD_UnavailableDataIsNotZero(t *testing.T) {
	s := mdServer(&mdProvider{statsErr: errors.New("indexer down")}, 100000)
	for _, path := range []string{"/llm.md", "/stats/llm.md"} {
		body := mdGet(s, path).Body.String()
		if strings.Contains(body, "Total blocks") || !strings.Contains(body, mdStatsUnavailable) {
			t.Errorf("%s: totals not reported as unavailable:\n%s", path, body)
		}
	}
	body := mdGet(mdServer(&mdProvider{contractErr: errors.New("timeout")}, 100000), "/address/"+mdToken+"/llm.md").Body.String()
	if strings.Contains(body, "**Verified:** No") || !strings.Contains(body, "**Verified:** Unknown") {
		t.Errorf("contract read failure shown as a verification result:\n%s", body)
	}
}

// A total the source marks unavailable reads "Unavailable", while a genuine zero
// stays a zero.
func TestLLMMD_UnavailableTotalsPerMetric(t *testing.T) {
	stats := &types.ChainStats{
		TotalBlocks: 121, TotalAddresses: 0, AvgBlockTime: 0,
		Unavailable: []string{"totalTransactions", "avgBlockTime"},
	}
	want := []string{
		"**Total blocks:** 121",
		"**Total transactions:** Unavailable",
		"**Total addresses:** 0",
		"**Average block time:** Unavailable",
	}
	s := mdServer(&mdProvider{stats: stats}, 100000)
	for _, path := range []string{"/llm.md", "/stats/llm.md"} {
		body := mdGet(s, path).Body.String()
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %q:\n%s", path, w, body)
			}
		}
	}
}

func TestLLMMD_BlockCountsFromHeader(t *testing.T) {
	body := mdGet(mdServer(&mdProvider{blockTxs: 300}, 100000), "/block/120/llm.md").Body.String()
	if !strings.Contains(body, "## Transactions (300)") || !strings.Contains(body, "Showing the first 1 of 300 transactions.") {
		t.Errorf("block page does not count from the header:\n%s", body)
	}
}

func TestLLMMD_TokenPaging(t *testing.T) {
	p := &mdProvider{holderTotal: 60}
	s := mdServer(p, 100000)
	if body := mdGet(s, "/token/"+mdToken+"/llm.md").Body.String(); !strings.Contains(body, "/llm.md?page=2)") {
		t.Errorf("no next-page link with 60 holders:\n%s", body)
	}
	if body := mdGet(s, "/token/"+mdToken+"/llm.md?page=3").Body.String(); strings.Contains(body, "?page=4") {
		t.Errorf("next-page link past the last page:\n%s", body)
	}
	// Transfers are never paged by offset: the indexer ignores it.
	for _, off := range p.transferOffsets {
		if off != 0 {
			t.Errorf("transfers requested at offset %d", off)
		}
	}
}

// Lists the indexer cannot page show no page numbers, totals or next links.
func TestLLMMD_UnpagedFeeds(t *testing.T) {
	s := mdServer(&mdProvider{}, 100000)
	for _, tab := range []string{"internal", "logs"} {
		body := mdGet(s, "/address/"+mdAddrA+"/llm.md?tab="+tab).Body.String()
		if strings.Contains(body, "Page ") || strings.Contains(body, "page=") {
			t.Errorf("tab=%s shows paging the indexer cannot back:\n%s", tab, body)
		}
	}
	body := mdGet(s, "/address/"+mdAddrA+"/llm.md").Body.String()
	if strings.Contains(body, "Internal transactions:") || strings.Contains(body, "Token transfers:") {
		t.Errorf("address page shows counts the indexer does not provide:\n%s", body)
	}
}

func TestMDCode(t *testing.T) {
	// A huge backtick run picks its fence in one pass, not one allocation per length.
	run := strings.Repeat("`", 100000)
	start := time.Now()
	d := newMDDoc("")
	d.code("", "x"+run+"y")
	if time.Since(start) > time.Second {
		t.Fatalf("fence selection took %s", time.Since(start))
	}
	if !strings.HasPrefix(d.String(), run+"`\n") {
		t.Errorf("fence is not one longer than the longest run")
	}
	// The body is kept byte for byte, trailing blank lines included.
	d = newMDDoc("")
	d.code("", "a\n\n")
	if got := d.String(); got != "```\na\n\n```\n" {
		t.Errorf("code body changed: %q", got)
	}
}

// manyRowsProvider returns more token transfers and internal transactions than a page shows.
type manyRowsProvider struct {
	*mdProvider
	n int
}

func (p manyRowsProvider) GetAllTransfersByTransaction(context.Context, string) ([]types.TokenTransfer, error) {
	out := make([]types.TokenTransfer, p.n)
	for i := range out {
		out[i] = types.TokenTransfer{TxHash: mdTxHash, TokenAddress: mdToken, From: mdAddrA, To: mdAddrB, Value: "1", BlockNumber: 120, TokenType: "ERC20", LogIndex: i}
	}
	return out, nil
}

func (p manyRowsProvider) GetAllInternalTransactionsByTx(context.Context, string) ([]types.InternalTransaction, error) {
	out := make([]types.InternalTransaction, p.n)
	for i := range out {
		to := mdAddrB
		out[i] = types.InternalTransaction{TxHash: mdTxHash, From: mdAddrA, To: &to, Value: "0", CallType: "call"}
	}
	return out, nil
}

// A batch transaction's tables stop at mdMaxTxRows rows and say so.
func TestLLMMD_TxTablesCapped(t *testing.T) {
	body := mdGet(mdServer(manyRowsProvider{&mdProvider{}, 300}, 100000), "/tx/"+mdTxHash+"/llm.md").Body.String()
	for _, want := range []string{
		"## Token transfers (300)", "Showing the first 100 of 300 token transfers.",
		"## Internal transactions (300)", "Showing the first 100 of 300 internal transactions.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
	if n := strings.Count(body, "\n| call |"); n != mdMaxTxRows {
		t.Errorf("%d internal rows, want %d", n, mdMaxTxRows)
	}
}

// A list cut at the read cap is reported as a lower bound on the page and in the
// Flow notes, never as the transaction's full count.
func TestLLMMD_TxListsAtReadCapSayTruncated(t *testing.T) {
	s := mdServer(manyRowsProvider{&mdProvider{}, types.MaxTxScopedRows}, 100000)
	body := mdGet(s, "/tx/"+mdTxHash+"/llm.md").Body.String()
	for _, want := range []string{
		"## Token transfers (5000 or more)", "Showing the first 100 of 5000 or more token transfers.",
		"## Internal transactions (5000 or more)", "Showing the first 100 of 5000 or more internal transactions.",
		"Only the first 5000 internal calls, events or token transfers of this transaction were read",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q", want)
		}
	}
	if strings.Contains(body, "Token transfers (5000)") {
		t.Error("a cut list is shown with an exact count")
	}
}

// A token's decimals come from its contract; a huge count is not padded.
func TestFormatUnitsBoundsDecimals(t *testing.T) {
	if got := formatUnits("5", 2147483647); got != "5 (raw units)" {
		t.Errorf("got %q", got)
	}
	if got := formatUnits("5", mdMaxDecimals); !strings.HasPrefix(got, "0.") {
		t.Errorf("77 decimals: got %q", got)
	}
}

// prunedTxProvider answers the transaction as the indexer does from the node for a
// pruned block: the transaction is there, its lists read empty.
type prunedTxProvider struct{ *mdProvider }

func (p prunedTxProvider) GetTransactionWithCategories(ctx context.Context, h string) (*types.Transaction, error) {
	tx, err := p.mdProvider.GetTransactionWithCategories(ctx, h)
	if tx != nil {
		tx.ServedFromNode = true
	}
	return tx, err
}
func (prunedTxProvider) GetAllTransfersByTransaction(context.Context, string) ([]types.TokenTransfer, error) {
	return nil, nil
}
func (prunedTxProvider) GetAllInternalTransactionsByTx(context.Context, string) ([]types.InternalTransaction, error) {
	return nil, nil
}
func (prunedTxProvider) GetAllLogsByTransaction(context.Context, string) ([]types.Log, error) {
	return nil, nil
}

// A pruned transaction's page says its lists are not available instead of "None.",
// and its flow says steps may be missing.
func TestLLMMD_PrunedTransaction(t *testing.T) {
	w := mdGet(mdServer(prunedTxProvider{&mdProvider{}}, 100000), "/tx/"+mdTxHash+"/llm.md")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	assertPrunedTxPage(t, w.Body.String())
}

func assertPrunedTxPage(t *testing.T, body string) {
	t.Helper()
	if !strings.Contains(body, mdText(txflow.PrunedNote)) {
		t.Errorf("flow lacks the pruned note:\n%s", body)
	}
	if n := strings.Count(body, mdPrunedList); n != 3 {
		t.Errorf("%d lists marked not available, want 3:\n%s", n, body)
	}
	for _, bad := range []string{"## Token transfers (0)", "## Internal transactions (0)", "## Logs (0)"} {
		if strings.Contains(body, bad) {
			t.Errorf("body claims %q", bad)
		}
	}
}

// The transaction page looks each token up once: the flow reuses the page's
// token lookups instead of reading them again.
func TestLLMMD_TransactionReadsTokensOnce(t *testing.T) {
	p := &mdProvider{}
	s := mdServer(p, 100000)
	if w := mdGet(s, "/tx/"+mdTxHash+"/llm.md"); w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if n := p.tokenCalls.Load(); n != 1 {
		t.Errorf("GetToken called %d times, want 1", n)
	}
}

// A slow stats read does not hold the page: past the stats bound the totals
// show as unavailable and the rest of the page renders.
func TestLLMMD_SlowStatsDoNotHoldThePage(t *testing.T) {
	s := mdServer(&mdProvider{statsHang: true}, 100000)
	s.mdStatsTimeout = 50 * time.Millisecond
	for _, path := range []string{"/llm.md", "/stats/llm.md"} {
		start := time.Now()
		w := mdGet(s, path)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), mdStatsUnavailable) {
			t.Errorf("%s: status %d, want 200 with unavailable totals: %s", path, w.Code, w.Body)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s took %v", path, d)
		}
	}
}

// The stats bound holds even when the provider does not watch the caller's
// context, as when a read joins another caller's in-flight cached fetch: the
// page gets its answer at the bound, and so does a caller that gives up first.
func TestLLMMD_StatsBoundHoldsWhenTheProviderIgnoresTheContext(t *testing.T) {
	block := make(chan struct{})
	defer close(block)
	s := mdServer(&mdProvider{statsBlock: block}, 100000)
	withinBound := func(name string, run func() error) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- run() }()
		select {
		case err := <-done:
			return err
		case <-time.After(2 * time.Second):
			t.Fatalf("%s waited for the blocked stats provider", name)
			return nil
		}
	}

	s.mdStatsTimeout = 50 * time.Millisecond
	err := withinBound("stats deadline", func() error {
		_, err := s.optionalChainStats(context.Background())
		return err
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err %v, want DeadlineExceeded", err)
	}

	s.mdStatsTimeout = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(20*time.Millisecond, cancel)
	defer timer.Stop()
	err = withinBound("caller cancellation", func() error {
		_, err := s.optionalChainStats(ctx)
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("caller gave up: err %v, want Canceled", err)
	}

	s.mdStatsTimeout = 50 * time.Millisecond
	err = withinBound("Markdown stats page", func() error {
		w := mdGet(s, "/stats/llm.md")
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), mdStatsUnavailable) {
			return fmt.Errorf("status %d, want 200 with unavailable totals: %s", w.Code, w.Body)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

// coldStatsProvider answers GetChainStats once release is closed, or fails
// with its context's error if that context ends first.
type coldStatsProvider struct {
	*mdProvider
	calls   atomic.Int32
	started chan struct{}
	release chan struct{}
}

func (p *coldStatsProvider) GetChainStats(ctx context.Context) (*types.ChainStats, error) {
	if p.calls.Add(1) == 1 {
		close(p.started)
	}
	select {
	case <-p.release:
		return p.mdProvider.GetChainStats(ctx)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// With the provider cache on, a Markdown stats read that starts the fetch on a
// cold cache gives up at its 6 s bound without cancelling the fetch: a
// /api/v1/stats request that joined gets the totals, the upstream is read
// once, and the next Markdown read is served from the cache.
func TestLLMMD_ColdCacheStatsReadDoesNotFailJoinedAPICallers(t *testing.T) {
	p := &coldStatsProvider{mdProvider: &mdProvider{}, started: make(chan struct{}), release: make(chan struct{})}
	s := mdServer(cache.NewProvider(p), 100000)
	s.mdStatsTimeout = 50 * time.Millisecond

	mdErr := make(chan error, 1)
	go func() {
		_, err := s.optionalChainStats(context.Background())
		mdErr <- err
	}()
	<-p.started

	apiResp := make(chan *httptest.ResponseRecorder, 1)
	go func() { apiResp <- mdGet(s, "/api/v1/stats") }()

	select {
	case err := <-mdErr:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Markdown stats read: err %v, want DeadlineExceeded", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Markdown stats read waited past its bound")
	}
	time.Sleep(20 * time.Millisecond) // past the Markdown bound, the fetch is still running
	close(p.release)

	select {
	case w := <-apiResp:
		var st types.ChainStats
		if w.Code != http.StatusOK {
			t.Fatalf("/api/v1/stats: status %d: %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(st.Unavailable) != 0 || st.TotalTransactions != 3000 {
			t.Fatalf("/api/v1/stats: %+v, want the fetched totals", st)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("/api/v1/stats did not answer")
	}

	st, err := s.optionalChainStats(context.Background())
	if err != nil || st == nil || st.TotalTransactions != 3000 {
		t.Fatalf("next Markdown read: %+v, %v; want the cached totals", st, err)
	}
	if n := p.calls.Load(); n != 1 {
		t.Errorf("upstream read %d times, want 1 (shared, then cached)", n)
	}
}

// A list that ends at pruned history still renders: the rows read, the flow
// with its pruned note, and a note that the lists may be incomplete.
func TestLLMMD_TransactionHistoryPruned(t *testing.T) {
	p := &mdProvider{logsErr: fmt.Errorf("%w: history pruned before block 900", types.ErrHistoryPruned)}
	w := mdGet(mdServer(p, 100000), "/tx/"+mdTxHash+"/llm.md")
	body := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, body)
	}
	for _, want := range []string{mdText(txflow.HistoryPrunedNote), mdHistoryPrunedLists, "## Logs"} {
		if !strings.Contains(body, want) {
			t.Errorf("page lacks %q:\n%s", want, body)
		}
	}
	if w := mdGet(mdServer(&mdProvider{}, 100000), "/tx/"+mdTxHash+"/llm.md"); strings.Contains(w.Body.String(), mdHistoryPrunedLists) {
		t.Error("an unpruned transaction carries the pruned note")
	}
}
