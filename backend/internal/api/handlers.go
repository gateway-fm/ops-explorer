package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"explorer/internal/rpc"
	"explorer/internal/types"
	"explorer/internal/version"
	"explorer/pkg/eth/common"
	"explorer/pkg/log"

	"github.com/go-chi/chi/v5"
)

const sourcifyAPIBase = "https://sourcify.dev/server"

const defaultLimit = 25

// statsTimeout caps the privacy proxy and node calls of GET /api/stats in
// privacy mode. It is a safety net against a hung call, not a performance
// target: slow but working calls are waited for, so large chains on modest
// hardware still show their numbers, and the stats card loads on its own, so
// nothing else on the page waits for it. The two calls run concurrently under
// the same cap. It must stay above the privacy proxy's own stats cap (5 s).
// A variable only so tests can shorten it.
var statsTimeout = 6 * time.Second

// publicChainFacts is the result of publicChainFactsFromRPC.
type publicChainFacts struct {
	totalBlocks  int64
	avgBlockTime float64
	ok           bool
}

func (s *Server) handleGetStats(w http.ResponseWriter, r *http.Request) {
	privacyEnabled := s.privacyClient != nil
	ctx := r.Context()
	// In privacy mode, totalTransactions / totalAddresses flow through from
	// the privacy proxy (RBAC-scoped per caller). totalBlocks and
	// avgBlockTime are public chain-level facts, so we pull them straight
	// from the node via RPC instead of relying on the proxy's view. The two
	// calls are independent and run concurrently.
	var rpcFacts chan publicChainFacts
	if privacyEnabled {
		w.Header().Set("Cache-Control", "private, no-store")
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, statsTimeout)
		defer cancel()
		if s.rpc != nil {
			rpcFacts = make(chan publicChainFacts, 1)
			rpcCtx := ctx
			go func() {
				total, avg, ok := publicChainFactsFromRPC(rpcCtx, s.rpc)
				rpcFacts <- publicChainFacts{totalBlocks: total, avgBlockTime: avg, ok: ok}
			}()
		}
	}
	upstream, err := s.provider.GetChainStats(ctx)
	var stats types.ChainStats
	if err != nil || upstream == nil {
		stats.Unavailable = types.ChainStatFields()
	} else {
		stats = *upstream
		stats.Unavailable = slices.Clone(upstream.Unavailable)
	}
	stats.PrivacyEnabled = privacyEnabled
	if privacyEnabled {
		suppressed := []string{"totalTokens"}
		if _, viewingAs := ImpersonationFromContext(ctx); viewingAs {
			// Older proxies can return totals for the target across organizations.
			suppressed = append(suppressed, "totalTransactions", "totalAddresses")
		}
		for _, field := range suppressed {
			if !slices.Contains(stats.Unavailable, field) {
				stats.Unavailable = append(stats.Unavailable, field)
			}
		}
	}

	if rpcFacts != nil {
		if facts := <-rpcFacts; facts.ok {
			stats.TotalBlocks = facts.totalBlocks
			if facts.avgBlockTime > 0 {
				stats.AvgBlockTime = facts.avgBlockTime
			}
			stats.Unavailable = slices.DeleteFunc(stats.Unavailable, func(field string) bool {
				return field == "totalBlocks" || (field == "avgBlockTime" && facts.avgBlockTime > 0)
			})
		}
	}
	stats.ZeroUnavailable()
	writeJSON(w, stats)
}

const (
	avgBlockSampleSize uint64  = 100
	avgBlockTimeMaxSec float64 = 3600 // 1h/block is the upper sanity bound
)

// publicChainFactsFromRPC returns chain height and, when there is a usable
// timestamp sample, average block time. The privacy proxy applies its group
// policy to each RPC method. A failed RPC call leaves both upstream fields
// untouched. An implausible or insufficient sample replaces only the height.
// The sample excludes genesis, whose timestamp can be zero on dev chains.
func publicChainFactsFromRPC(ctx context.Context, c *rpc.Client) (totalBlocks int64, avgBlockTime float64, ok bool) {
	latest, err := c.BlockNumber(ctx)
	if err != nil {
		log.Debug("public chain facts: eth_blockNumber denied or failed", "error", err)
		return 0, 0, false
	}
	// totalBlocks counts genesis as well.
	totalBlocks = int64(latest) + 1

	// Need at least block 1 to sample without touching genesis.
	if latest < 2 {
		return totalBlocks, 0, true
	}
	earliestSample := uint64(1)
	if latest > avgBlockSampleSize {
		earliestSample = latest - avgBlockSampleSize
	}
	window := latest - earliestSample

	latestTS, err := c.RawBlockTimestamp(ctx, latest)
	if err != nil {
		log.Debug("public chain facts: latest block timestamp denied or failed", "block", latest, "error", err)
		return 0, 0, false
	}
	earlierTS, err := c.RawBlockTimestamp(ctx, earliestSample)
	if err != nil {
		log.Debug("public chain facts: earlier block timestamp denied or failed", "block", earliestSample, "error", err)
		return 0, 0, false
	}
	if latestTS <= earlierTS {
		return totalBlocks, 0, true
	}
	avg := float64(latestTS-earlierTS) / float64(window)
	if avg <= 0 || avg > avgBlockTimeMaxSec {
		// Implausible — happens on dev chains that initialise early
		// block timestamps to 0. Skip the override and let upstream win.
		return totalBlocks, 0, true
	}
	return totalBlocks, avg, true
}

func (s *Server) handleGetPrice(w http.ResponseWriter, r *http.Request) {
	if s.price == nil {
		http.Error(w, "price service not available", http.StatusServiceUnavailable)
		return
	}

	priceData, err := s.price.GetPrice(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, priceData)
}

func (s *Server) handleGetGasPrices(w http.ResponseWriter, r *http.Request) {
	if !s.gasPricesEnabled {
		writeJSON(w, map[string]any{
			"enabled":   false,
			"slow":      nil,
			"normal":    nil,
			"fast":      nil,
			"updatedAt": time.Now().UTC().Format(time.RFC3339),
		})
		return
	}

	slow, normal, fast, baseFee, err := s.provider.GetGasPrices(r.Context(), 20)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"enabled":   true,
		"slow":      gweiPriceFromWei(slow),
		"normal":    gweiPriceFromWei(normal),
		"fast":      gweiPriceFromWei(fast),
		"baseFee":   gweiPriceFromWei(baseFee),
		"updatedAt": time.Now().UTC().Format(time.RFC3339),
	})
}

func gweiPriceFromWei(wei *uint64) map[string]any {
	if wei == nil {
		return nil
	}
	return map[string]any{"price": float64(*wei) / 1e9}
}

func (s *Server) handleGetBlocks(w http.ResponseWriter, r *http.Request) {
	limit := parseLimit(r)
	beforeBlock := parseBeforeBlock(r)

	blocks, err := s.provider.GetBlocks(r.Context(), limit+1, beforeBlock)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := paginate(blocks, limit, func(b types.Block) string {
		return strconv.FormatUint(b.Number, 10)
	})
	resp.AddressInfo = s.enrichBlockAddresses(r.Context(), resp.Data)
	writeJSON(w, resp)
}

func (s *Server) enrichBlockAddresses(ctx context.Context, blocks []types.Block) map[string]types.RowAddressInfo {
	addrs := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Miner != "" {
			addrs = append(addrs, b.Miner)
		}
	}
	return s.lookupAddressInfo(ctx, addrs)
}

func (s *Server) handleGetLatestBlock(w http.ResponseWriter, r *http.Request) {
	blocks, err := s.provider.GetBlocks(r.Context(), 1, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if len(blocks) == 0 {
		http.Error(w, "no blocks found", http.StatusNotFound)
		return
	}

	writeJSON(w, blocks[0])
}

func (s *Server) handleGetBlock(w http.ResponseWriter, r *http.Request) {
	numberStr := chi.URLParam(r, "number")
	number, err := strconv.ParseUint(numberStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid block number", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	block, err := s.provider.GetBlock(ctx, number)
	if err != nil {
		writeReadError(w, err, "block")
		return
	}

	if block == nil {
		if err := s.provider.IndexBlock(ctx, number); err != nil {
			http.Error(w, "block not found", http.StatusNotFound)
			return
		}
		block, err = s.provider.GetBlock(ctx, number)
		if err != nil || block == nil {
			http.Error(w, "block not found after indexing", http.StatusInternalServerError)
			return
		}
	}

	txs, err := s.provider.GetTransactionsByBlock(ctx, number)
	if err != nil {
		writeReadError(w, err, "block")
		return
	}

	writeJSON(w, map[string]any{
		"block":        block,
		"transactions": txs,
	})
}

func (s *Server) handleGetBlockInternalTxs(w http.ResponseWriter, r *http.Request) {
	numberStr := chi.URLParam(r, "number")
	number, err := strconv.ParseUint(numberStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid block number", http.StatusBadRequest)
		return
	}

	internalTxs, err := s.provider.GetInternalTransactionsByBlock(r.Context(), number)
	if err != nil {
		writeReadError(w, err, "block")
		return
	}

	if internalTxs == nil {
		internalTxs = []types.InternalTransaction{}
	}

	writeJSON(w, internalTxs)
}

func (s *Server) handleGetTransactions(w http.ResponseWriter, r *http.Request) {
	pageStr := r.URL.Query().Get("page")
	if pageStr != "" {
		s.handleGetTransactionsPaginated(w, r)
		return
	}

	limit := parseLimit(r)
	beforeBlock := parseBeforeBlock(r)

	txs, err := s.provider.GetTransactionsWithCategories(r.Context(), limit+1, beforeBlock)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := paginate(txs, limit, func(tx types.Transaction) string {
		return strconv.FormatUint(tx.BlockNumber, 10)
	})
	resp.AddressInfo = s.enrichTxAddresses(r.Context(), resp.Data)
	writeJSON(w, resp)
}

func (s *Server) enrichTxAddresses(ctx context.Context, txs []types.Transaction) map[string]types.RowAddressInfo {
	addrs := make([]string, 0, 3*len(txs))
	for _, tx := range txs {
		if tx.From != "" {
			addrs = append(addrs, tx.From)
		}
		if tx.To != nil && *tx.To != "" {
			addrs = append(addrs, *tx.To)
		}
		if tx.ContractAddress != nil && *tx.ContractAddress != "" {
			addrs = append(addrs, *tx.ContractAddress)
		}
	}
	return s.lookupAddressInfo(ctx, addrs)
}

// lookupAddressInfo returns one entry per unique address — including EOAs
// as {isContract: false} — so the frontend can distinguish "enrichment ran,
// EOA" from "no enrichment". An address whose contract lookup failed gets
// {unknown: true}: it was tried, so the frontend must not retry it per row,
// and it is not claimed to be an EOA. Fan-out is deduped here and cached by
// CachingProvider where one wraps the provider (not in privacy mode).
func (s *Server) lookupAddressInfo(ctx context.Context, addrs []string) map[string]types.RowAddressInfo {
	if len(addrs) == 0 {
		return nil
	}

	unique := make(map[string]struct{}, len(addrs))
	for _, a := range addrs {
		unique[strings.ToLower(a)] = struct{}{}
	}

	type entry struct {
		key  string
		info types.RowAddressInfo
	}
	resCh := make(chan entry, len(unique))
	var wg sync.WaitGroup
	for addr := range unique {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			contract, err := s.provider.GetContract(ctx, addr)
			if err != nil {
				resCh <- entry{key: addr, info: types.RowAddressInfo{Unknown: true}}
				return
			}
			info := types.RowAddressInfo{}
			if contract != nil {
				info.IsContract = true
				if contract.IsVerified && contract.ContractName != nil {
					info.Name = *contract.ContractName
				}
			}
			resCh <- entry{key: addr, info: info}
		}(addr)
	}
	wg.Wait()
	close(resCh)

	out := make(map[string]types.RowAddressInfo, len(unique))
	for e := range resCh {
		out[e.key] = e.info
	}
	return out
}

func (s *Server) handleGetTransactionsPaginated(w http.ResponseWriter, r *http.Request) {
	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	txs, total, err := s.provider.GetTransactionsPaginatedWithCategories(r.Context(), page, pageSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if txs == nil {
		txs = []types.Transaction{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.Transaction]{
		Data:       txs,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetTransaction(w http.ResponseWriter, r *http.Request) {
	hash := chi.URLParam(r, "hash")
	if !strings.HasPrefix(hash, "0x") {
		hash = "0x" + hash
	}

	ctx := r.Context()

	tx, err := s.provider.GetTransactionWithCategories(ctx, hash)
	if err != nil {
		if errors.Is(err, errProviderNotFound) {
			// In privacy mode a 404 is deliberately ambiguous: the transaction
			// may exist but be outside the caller's visibility. Do not probe the
			// node or trigger reindexing, which would turn that opaque denial into
			// an existence/timing oracle.
			if _, callerScoped := s.provider.(CallerScopedProvider); callerScoped {
				http.Error(w, "transaction not found", http.StatusNotFound)
				return
			}
			tx = nil
		} else {
			writeReadError(w, err, "transaction")
			return
		}
	}

	if tx == nil {
		_, blockNumber, err := s.provider.GetTransactionByHashRPC(ctx, hash)
		if err != nil || blockNumber == nil {
			http.Error(w, "transaction not found", http.StatusNotFound)
			return
		}

		if err := s.provider.IndexBlock(ctx, *blockNumber); err != nil {
			// The node has the transaction but the index does not (not indexed
			// yet, or pruned). A provider that cannot index on demand answers as
			// the public API does: 404.
			if errors.Is(err, ErrOnDemandIndexingUnavailable) {
				http.Error(w, "transaction not found in the explorer's index", http.StatusNotFound)
				return
			}
			log.Warn("on-demand block indexing failed", "block", *blockNumber, "error", LogSafeError(err))
			http.Error(w, "failed to index block", http.StatusInternalServerError)
			return
		}

		tx, err = s.provider.GetTransactionWithCategories(ctx, hash)
		if err != nil || tx == nil {
			http.Error(w, "transaction not found after indexing", http.StatusInternalServerError)
			return
		}
	}

	if tx.TxType == types.TxTypeDeposit {
		deposit, err := s.provider.GetOPDeposit(ctx, tx.Hash)
		if err == nil && deposit != nil {
			writeJSON(w, types.TransactionWithDeposit{
				Transaction: *tx,
				OPDeposit:   deposit,
			})
			return
		}
	}

	writeJSON(w, tx)
}

func (s *Server) handleGetAddress(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	ctx := r.Context()

	stats, err := s.provider.GetAddressStats(ctx, address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	balance, err := s.provider.GetBalance(ctx, address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	code, err := s.provider.GetCode(ctx, address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	info := &types.AddressInfo{
		Address:            address,
		Balance:            *balance,
		TxCount:            stats.TxCount,
		InternalTxCount:    stats.InternalTxCount,
		TokenTransferCount: stats.TokenTransferCount,
		IsContract:         len(code) > 0 && string(code) != "0x",
	}

	writeJSON(w, info)
}

func (s *Server) handleGetAddressTransactions(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	limit := parseLimit(r)
	cursor := parseCursor(r)
	beforeBlock := parseBeforeBlock(r)

	txs, nextCursor, err := s.provider.GetTransactionsByAddress(r.Context(), address, limit, cursor, beforeBlock)
	if errors.Is(err, types.ErrHistoryPruned) {
		writeJSON(w, prunedPage[types.Transaction]())
		return
	}
	if err != nil {
		writeReadError(w, err, "address transactions")
		return
	}

	writeJSON(w, cursorPage(txs, nextCursor))
}

func (s *Server) handleGetContract(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	contract, err := s.provider.GetContract(r.Context(), address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if contract == nil {
		http.Error(w, "contract not found", http.StatusNotFound)
		return
	}

	writeJSON(w, contract)
}

func (s *Server) handleUpdateContractABI(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	var req struct {
		ABI json.RawMessage `json:"abi"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if len(req.ABI) == 0 {
		http.Error(w, "abi is required", http.StatusBadRequest)
		return
	}

	var abiArray []json.RawMessage
	if err := json.Unmarshal(req.ABI, &abiArray); err != nil {
		http.Error(w, "abi must be a valid JSON array", http.StatusBadRequest)
		return
	}

	if err := s.provider.UpdateContractABI(r.Context(), address, req.ABI); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.invalidateContract(address)

	writeJSON(w, map[string]any{"success": true, "address": address})
}

func (s *Server) handleGetAddressTransfers(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	limit := parseLimit(r)
	cursor := parseCursor(r)
	beforeBlock := parseBeforeBlock(r)

	transfers, nextCursor, err := s.provider.GetTransfersByAddress(r.Context(), address, limit, cursor, beforeBlock)
	if errors.Is(err, types.ErrHistoryPruned) {
		writeJSON(w, prunedPage[types.TokenTransfer]())
		return
	}
	if err != nil {
		writeReadError(w, err, "address transfers")
		return
	}

	writeJSON(w, cursorPage(transfers, nextCursor))
}

func (s *Server) handleGetTransactionTransfers(w http.ResponseWriter, r *http.Request) {
	hash := chi.URLParam(r, "hash")
	if !strings.HasPrefix(hash, "0x") {
		hash = "0x" + hash
	}

	cursor, limit := TxScopedPageParams(r)
	transfers, next, err := s.provider.GetTransfersByTransactionPage(r.Context(), hash, cursor, limit)
	// Pruned history ends the list: what was read, no next page.
	pruned := errors.Is(err, types.ErrHistoryPruned)
	if err != nil && !pruned {
		http.Error(w, err.Error(), TxScopedPageStatus(err))
		return
	}

	if transfers == nil {
		transfers = []types.TokenTransfer{}
	}

	page := cursorPage(transfers, next)
	page.HistoryPruned = pruned
	writeJSON(w, page)
}

func (s *Server) handleGetTransactionLogs(w http.ResponseWriter, r *http.Request) {
	hash := chi.URLParam(r, "hash")
	if !strings.HasPrefix(hash, "0x") {
		hash = "0x" + hash
	}

	cursor, limit := TxScopedPageParams(r)
	logs, next, err := s.provider.GetLogsByTransactionPage(r.Context(), hash, cursor, limit)
	// Pruned history ends the list: what was read, no next page.
	pruned := errors.Is(err, types.ErrHistoryPruned)
	if err != nil && !pruned {
		http.Error(w, err.Error(), TxScopedPageStatus(err))
		return
	}

	if logs == nil {
		logs = []types.Log{}
	}

	page := cursorPage(logs, next)
	page.HistoryPruned = pruned
	writeJSON(w, page)
}

func (s *Server) handleGetAccounts(w http.ResponseWriter, r *http.Request) {
	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	ctx := r.Context()

	accounts, total, err := s.provider.GetAccountsPaginated(ctx, page, pageSize)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var accountList []types.AccountListItem
	for _, acc := range accounts {
		balance, err := s.provider.GetBalance(ctx, acc.Address)
		if err != nil {
			zero := types.JSONString("0")
			balance = &zero
		}
		isContract, _ := s.provider.IsContract(ctx, acc.Address)
		accountList = append(accountList, types.AccountListItem{
			Address:    acc.Address,
			Balance:    *balance,
			TxCount:    acc.TxCount,
			IsContract: isContract,
		})
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.AccountListItem]{
		Data:       accountList,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetTransactionHistory(w http.ResponseWriter, r *http.Request) {
	intervalStr := r.URL.Query().Get("interval")
	limitStr := r.URL.Query().Get("limit")

	interval := 60
	if intervalStr != "" {
		if i, err := strconv.Atoi(intervalStr); err == nil && i > 0 {
			interval = i
		}
	}

	limit := 30
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 100 {
			limit = l
		}
	}

	history, err := s.provider.GetTransactionHistory(r.Context(), interval, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if history == nil {
		history = []types.TxHistoryPoint{}
	}

	writeJSON(w, history)
}

func (s *Server) handleSearchSuggestions(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) < 1 {
		writeJSON(w, types.SearchSuggestionsResponse{Query: q, Suggestions: []types.SearchSuggestion{}})
		return
	}

	suggestions, err := s.provider.SearchSuggestions(r.Context(), q, 10)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if suggestions == nil {
		suggestions = []types.SearchSuggestion{}
	}

	writeJSON(w, types.SearchSuggestionsResponse{
		Query:       q,
		Suggestions: suggestions,
	})
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		http.Error(w, "query required", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	if num, err := strconv.ParseUint(q, 10, 64); err == nil {
		block, err := s.provider.GetBlock(ctx, num)
		if err == nil && block != nil {
			writeJSON(w, map[string]any{"type": "block", "data": block})
			return
		}
		if err := s.provider.IndexBlock(ctx, num); err == nil {
			block, _ = s.provider.GetBlock(ctx, num)
			if block != nil {
				writeJSON(w, map[string]any{"type": "block", "data": block})
				return
			}
		}
	}

	if strings.HasPrefix(q, "0x") && len(q) == 66 {
		tx, err := s.provider.GetTransaction(ctx, q)
		if err == nil && tx != nil {
			writeJSON(w, map[string]any{"type": "transaction", "data": tx})
			return
		}
		_, blockNumber, err := s.provider.GetTransactionByHashRPC(ctx, q)
		if err == nil && blockNumber != nil {
			if err := s.provider.IndexBlock(ctx, *blockNumber); err == nil {
				tx, _ = s.provider.GetTransaction(ctx, q)
				if tx != nil {
					writeJSON(w, map[string]any{"type": "transaction", "data": tx})
					return
				}
			}
		}
	}

	if common.IsHexAddress(q) {
		address := common.HexToAddress(q).Hex()

		// No separate visibility check needed — in privacy mode the
		// ProxyDataProvider already filters results through the proxy.
		// If GetAddressStats returns data, the user is allowed to see it.
		stats, _ := s.provider.GetAddressStats(ctx, address)
		writeJSON(w, map[string]any{"type": "address", "data": stats})
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) handleGetChainInfo(w http.ResponseWriter, r *http.Request) {
	if s.chainInfo == nil {
		http.Error(w, "chain info not available", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, s.chainInfo.Get())
}

func writeJSON(w http.ResponseWriter, data any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func parseLimit(r *http.Request) int {
	if l := r.URL.Query().Get("limit"); l != "" {
		if limit, err := strconv.Atoi(l); err == nil && limit > 0 && limit <= 100 {
			return limit
		}
	}
	return defaultLimit
}

func parseOffset(r *http.Request) int {
	if o := r.URL.Query().Get("offset"); o != "" {
		if offset, err := strconv.Atoi(o); err == nil && offset >= 0 {
			return offset
		}
	}
	return 0
}

func parseBeforeBlock(r *http.Request) *uint64 {
	if b := r.URL.Query().Get("before"); b != "" {
		if before, err := strconv.ParseUint(b, 10, 64); err == nil {
			return &before
		}
	}
	return nil
}

// parseCursor reads the opaque keyset cursor (RD-1149). It is passed through to
// the provider verbatim; the block-explorer BFF never interprets it. When set it
// takes precedence over ?before= (the provider enforces the precedence).
func parseCursor(r *http.Request) string {
	return r.URL.Query().Get("cursor")
}

// cursorPage wraps a keyset-paginated page in the shared PaginatedResponse. The
// provider already returns the authoritative next-page cursor ("" == exhausted),
// so HasMore is simply nextCursor != "" — no over-fetch sentinel needed.
//
// A nil page is normalized to an empty slice so Data marshals as [] rather than
// null (PaginatedResponse.Data has no omitempty and the frontend treats it as
// T[]); this mirrors publicapi.cursorPage.
// prunedPage is a list that ended at history the indexer has pruned: no rows,
// no next page, and historyPruned set, as a transaction's lists answer.
func prunedPage[T any]() types.PaginatedResponse[T] {
	page := cursorPage[T](nil, "")
	page.HistoryPruned = true
	return page
}

// writeReadError answers a failed provider read with ReadErrorAnswer: a fixed
// message, never the source's error text. A 500's cause is logged.
func writeReadError(w http.ResponseWriter, err error, what string) {
	code, msg := ReadErrorAnswer(err, what)
	switch code {
	case http.StatusInternalServerError:
		log.Warn("explorer read failed", "what", what, "error", LogSafeError(err))
	case http.StatusBadRequest:
		log.Info("explorer read rejected", "what", what, "error", LogSafeError(err))
	}
	http.Error(w, msg, code)
}

func cursorPage[T any](items []T, nextCursor string) types.PaginatedResponse[T] {
	if items == nil {
		items = []T{}
	}
	resp := types.PaginatedResponse[T]{Data: items, HasMore: nextCursor != ""}
	if nextCursor != "" {
		c := nextCursor
		resp.NextCursor = &c
	}
	return resp
}

// paginate trims an over-fetched (limit+1) slice and emits the next-page
// cursor. BUG-7: the cursor was strconv.Itoa(len(items)) — the page length,
// useless as a ?before= value (paging is by block number). cursorFn extracts
// the real cursor (the last returned row's block number) so ?before= pages
// forward with no dupes/gaps.
func paginate[T any](items []T, limit int, cursorFn func(T) string) types.PaginatedResponse[T] {
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}

	var nextCursor *string
	if hasMore && len(items) > 0 {
		cursor := cursorFn(items[len(items)-1])
		nextCursor = &cursor
	}

	return types.PaginatedResponse[T]{
		Data:       items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}
}

func (s *Server) handleHealthCheck(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	_, err := s.provider.GetLatestBlockNumber(ctx)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]any{"status": "unhealthy", "database": "down", "error": err.Error()})
		return
	}

	_, err = s.provider.GetLatestBlockNumber(ctx)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]any{"status": "unhealthy", "rpc": "down", "error": err.Error()})
		return
	}

	writeJSON(w, map[string]any{"status": "healthy", "database": "up", "rpc": "up"})
}

func (s *Server) handleLivenessCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"status": "alive"})
}

// handleVersion returns the build identity (version / commit / build time) of
// the running binary, injected via -ldflags at build time. It is unauthenticated
// by design: the explorer's own build version is surfaced in the UI footer (as
// is conventional for block explorers) and exposes no chain data.
func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"version":   version.Version,
		"commit":    version.Commit,
		"buildTime": version.BuildTime,
	})
}

// handleReadinessCheck is the Kubernetes readiness probe. It reports whether
// THIS pod can accept traffic, based only on the pod's own state — it does NOT
// probe upstreams (chain-indexer gRPC in standalone mode, or the privacy-proxy
// backend in privacy mode).
//
// RD-1181: it used to call s.provider.GetLatestBlockNumber and return 503 when
// that failed. In privacy mode that call is an HTTP round-trip to the
// privacy-proxy backend, so a transient proxy outage flipped every explorer pod
// to NOT-READY — the classic cascading-readiness anti-pattern. A downstream
// marking itself out of service because an upstream is down doesn't restore the
// upstream; it just propagates the outage (observed: ~6 days of 503 flapping
// tracking the proxy's restarts, plus an Argo deploy deadlock when both were
// rolled together). Upstream reachability is an observability concern — see the
// dependency-aware GET /health (handleHealthCheck) — never a readiness gate.
//
// The only thing that makes this pod not-ready is graceful shutdown: on SIGTERM
// (draining), we report 503 so Kubernetes removes the pod from the Service
// endpoints before in-flight requests are cut. That is the readiness signal
// that liveness cannot express.
func (s *Server) handleReadinessCheck(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		writeJSON(w, map[string]any{"ready": false, "reason": "shutting down"})
		return
	}

	writeJSON(w, map[string]any{"ready": true})
}

func (s *Server) handleGetTokens(w http.ResponseWriter, r *http.Request) {
	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")
	tokenType := NormalizeTokenType(r.URL.Query().Get("type"))
	search := strings.TrimSpace(r.URL.Query().Get("search"))

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	offset := (page - 1) * pageSize
	tokens, total, err := s.provider.GetTokens(r.Context(), pageSize, offset, tokenType, search)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if tokens == nil {
		tokens = []types.Token{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.Token]{
		Data:       tokens,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetToken(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	token, err := s.provider.GetToken(r.Context(), address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if token == nil {
		http.Error(w, "token not found", http.StatusNotFound)
		return
	}

	writeJSON(w, token)
}

func (s *Server) handleGetTokenHolders(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	offset := (page - 1) * pageSize
	holders, total, err := s.provider.GetTokenHolders(r.Context(), address, pageSize, offset)
	if err != nil {
		log.Warn("token holders lookup failed", "error", err) // P-3: address omitted (PII in privacy mode)
		http.Error(w, "failed to get token holders", http.StatusInternalServerError)
		return
	}

	if holders == nil {
		holders = []types.TokenHolder{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.TokenHolder]{
		Data:       holders,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetTokenInventory(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	// Optional: filter to a single token id (powers the per-NFT detail page).
	tokenID := r.URL.Query().Get("tokenId")

	offset := (page - 1) * pageSize
	items, total, err := s.provider.GetTokenInventory(r.Context(), address, tokenID, pageSize, offset)
	if err != nil {
		log.Warn("token inventory lookup failed", "error", err) // P-3: address omitted (PII in privacy mode)
		http.Error(w, "failed to get token inventory", http.StatusInternalServerError)
		return
	}

	if items == nil {
		items = []types.TokenInventoryItem{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.TokenInventoryItem]{
		Data:       items,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetTokenTransfers(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	offset := (page - 1) * pageSize
	transfers, total, err := s.provider.GetTransfersByToken(r.Context(), address, pageSize, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if transfers == nil {
		transfers = []types.TokenTransfer{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.TokenTransfer]{
		Data:       transfers,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

// NormalizeTokenType canonicalises a user-supplied token-standard filter to
// "ERC20"/"ERC721"/"ERC1155", or "" for anything unrecognised (= all).
func NormalizeTokenType(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "ERC20":
		return "ERC20"
	case "ERC721":
		return "ERC721"
	case "ERC1155":
		return "ERC1155"
	default:
		return ""
	}
}

// ParseTransferTokenType preserves the established V1 case/space aliases,
// while unknown or duplicate filters must never broaden into an all feed.
func ParseTransferTokenType(values url.Values) (string, error) {
	items, present := values["type"]
	if !present {
		return "", nil
	}
	if len(items) != 1 {
		return "", fmt.Errorf("invalid token-standard filter")
	}
	if items[0] == "" {
		return "", nil
	}
	canonical := NormalizeTokenType(items[0])
	if canonical == "" {
		return "", fmt.Errorf("invalid token-standard filter")
	}
	return canonical, nil
}

func (s *Server) handleGetAllTransfers(w http.ResponseWriter, r *http.Request) {
	values, queryErr := url.ParseQuery(r.URL.RawQuery)
	tokenType, filterErr := ParseTransferTokenType(values)
	if queryErr != nil || filterErr != nil {
		http.Error(w, "invalid token-standard filter", http.StatusBadRequest)
		return
	}
	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	// Optional token-standard filter (ERC20/ERC721/ERC1155); empty = all.
	offset := (page - 1) * pageSize
	transfers, total, err := s.provider.GetAllTransfers(r.Context(), tokenType, pageSize, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if transfers == nil {
		transfers = []types.TokenTransfer{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.TokenTransfer]{
		Data:       transfers,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetTransactionInternalTxs(w http.ResponseWriter, r *http.Request) {
	hash := chi.URLParam(r, "hash")
	if !strings.HasPrefix(hash, "0x") {
		hash = "0x" + hash
	}

	cursor, limit := TxScopedPageParams(r)
	internalTxs, next, err := s.provider.GetInternalTransactionsByTxPage(r.Context(), hash, cursor, limit)
	// Pruned history ends the list: what was read, no next page.
	pruned := errors.Is(err, types.ErrHistoryPruned)
	if err != nil && !pruned {
		http.Error(w, err.Error(), TxScopedPageStatus(err))
		return
	}

	if internalTxs == nil {
		internalTxs = []types.InternalTransaction{}
	}

	page := cursorPage(internalTxs, next)
	page.HistoryPruned = pruned
	writeJSON(w, page)
}

func (s *Server) handleGetAddressInternalTxs(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	offset := (page - 1) * pageSize
	internalTxs, total, err := s.provider.GetInternalTransactionsByAddress(r.Context(), address, pageSize, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if internalTxs == nil {
		internalTxs = []types.InternalTransaction{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.InternalTransaction]{
		Data:       internalTxs,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetLogs(w http.ResponseWriter, r *http.Request) {
	addressStr := r.URL.Query().Get("address")
	topic0Str := r.URL.Query().Get("topic0")
	fromBlockStr := r.URL.Query().Get("fromBlock")
	toBlockStr := r.URL.Query().Get("toBlock")
	limitStr := r.URL.Query().Get("limit")

	var address, topic0 *string
	var fromBlock, toBlock *uint64

	if addressStr != "" && common.IsHexAddress(addressStr) {
		addr := common.HexToAddress(addressStr).Hex()
		address = &addr
	}
	if topic0Str != "" {
		topic0 = &topic0Str
	}
	if fromBlockStr != "" {
		if fb, err := strconv.ParseUint(fromBlockStr, 10, 64); err == nil {
			fromBlock = &fb
		}
	}
	if toBlockStr != "" {
		if tb, err := strconv.ParseUint(toBlockStr, 10, 64); err == nil {
			toBlock = &tb
		}
	}

	limit := 100
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil && l > 0 && l <= 1000 {
			limit = l
		}
	}

	logs, err := s.provider.GetLogs(r.Context(), address, topic0, fromBlock, toBlock, limit)
	if err != nil {
		if ReadErrorStatus(err) == http.StatusBadRequest {
			log.Info("explorer read rejected", "what", "logs", "error", LogSafeError(err))
			http.Error(w, "invalid logs query: set an address, a topic0 or a block range", http.StatusBadRequest)
			return
		}
		writeReadError(w, err, "logs")
		return
	}

	if logs == nil {
		logs = []types.Log{}
	}

	writeJSON(w, logs)
}

func (s *Server) handleGetSyncStatus(w http.ResponseWriter, r *http.Request) {
	status, err := s.provider.GetSyncStatus(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	latestOnChain, err := s.provider.GetLatestBlockNumber(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	writeJSON(w, map[string]any{
		"syncStatus":       status,
		"latestChainBlock": latestOnChain,
		"blocksRemaining":  int64(latestOnChain) - int64(status.LastIndexedBlock),
		"isSynced":         status.LastIndexedBlock >= latestOnChain,
	})
}

func (s *Server) handleGetAddressLogs(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	pageStr := r.URL.Query().Get("page")
	pageSizeStr := r.URL.Query().Get("pageSize")

	page := 1
	if pageStr != "" {
		if p, err := strconv.Atoi(pageStr); err == nil && p > 0 {
			page = p
		}
	}

	pageSize := 25
	if pageSizeStr != "" {
		if ps, err := strconv.Atoi(pageSizeStr); err == nil && ps > 0 && ps <= 100 {
			pageSize = ps
		}
	}

	offset := (page - 1) * pageSize
	logs, total, err := s.provider.GetLogsByAddress(r.Context(), address, pageSize, offset)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if logs == nil {
		logs = []types.Log{}
	}

	totalPages := computeTotalPages(total, pageSize)

	writeJSON(w, types.OffsetPaginatedResponse[types.Log]{
		Data:       logs,
		Total:      total,
		Page:       page,
		PageSize:   pageSize,
		TotalPages: totalPages,
	})
}

func (s *Server) handleGetAddressTokenBalances(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	balances, err := s.provider.GetTokenBalances(r.Context(), address)
	if err != nil {
		log.Warn("token balances lookup failed", "error", err) // P-3: address omitted (PII in privacy mode)
		http.Error(w, "failed to get token balances", http.StatusInternalServerError)
		return
	}

	if balances == nil {
		balances = []types.Balance{}
	}

	writeJSON(w, balances)
}

func (s *Server) handleFetchSourcify(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	chainIDStr := r.URL.Query().Get("chainId")
	if chainIDStr == "" {
		// Use the explorer's own chain ID from RPC
		chainID, err := s.provider.GetChainID(r.Context())
		if err == nil && chainID > 0 {
			chainIDStr = strconv.FormatUint(chainID, 10)
		} else {
			chainIDStr = "1"
		}
	}

	// Validate chainIDStr to prevent SSRF
	if _, err := strconv.ParseUint(chainIDStr, 10, 64); err != nil {
		http.Error(w, "invalid chainId", http.StatusBadRequest)
		return
	}

	url := fmt.Sprintf("%s/v2/contract/%s/%s?fields=sources,metadata", s.sourcifyBase(), chainIDStr, address)
	resp, err := s.sourcifyClient().Get(url)
	if err != nil {
		http.Error(w, "failed to fetch from Sourcify: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, "failed to read Sourcify response: "+err.Error(), http.StatusBadGateway)
		return
	}

	if sourcifyNotVerified(resp.StatusCode, body) {
		http.Error(w, "contract not verified on Sourcify", http.StatusNotFound)
		return
	}

	if resp.StatusCode != http.StatusOK {
		http.Error(w, fmt.Sprintf("Sourcify error: %s", string(body)), resp.StatusCode)
		return
	}

	var contract struct {
		Sources map[string]struct {
			Content string `json:"content"`
		} `json:"sources"`
		Metadata struct {
			Output struct {
				ABI json.RawMessage `json:"abi"`
			} `json:"output"`
			Settings struct {
				CompilationTarget map[string]string `json:"compilationTarget"`
			} `json:"settings"`
			Compiler struct {
				Version string `json:"version"`
			} `json:"compiler"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &contract); err != nil {
		http.Error(w, "failed to parse Sourcify response: "+err.Error(), http.StatusInternalServerError)
		return
	}

	abi := contract.Metadata.Output.ABI
	compilerVersion := contract.Metadata.Compiler.Version
	var contractName, targetPath string
	for path, name := range contract.Metadata.Settings.CompilationTarget {
		targetPath, contractName = path, name
		break
	}

	var sourceCode string
	if src, ok := contract.Sources[targetPath]; ok {
		sourceCode = src.Content
	} else {
		paths := make([]string, 0, len(contract.Sources))
		for path := range contract.Sources {
			if strings.HasSuffix(path, ".sol") {
				paths = append(paths, path)
			}
		}
		sort.Strings(paths)
		if len(paths) > 0 {
			sourceCode = contract.Sources[paths[0]].Content
		}
	}

	if len(abi) == 0 {
		http.Error(w, "no ABI found in Sourcify response", http.StatusNotFound)
		return
	}

	if err := s.provider.VerifyContract(r.Context(), address, contractName, compilerVersion, false, sourceCode, abi, "", "", "", 0); err != nil {
		http.Error(w, "failed to save contract: "+err.Error(), http.StatusInternalServerError)
		return
	}
	s.invalidateContract(address)

	writeJSON(w, map[string]any{
		"success":         true,
		"address":         address,
		"contractName":    contractName,
		"compilerVersion": compilerVersion,
		"abiLength":       len(abi),
	})
}

func sourcifyNotVerified(status int, body []byte) bool {
	switch status {
	case http.StatusNotFound:
		return true
	case http.StatusBadRequest:
		var e struct {
			CustomCode string `json:"customCode"`
		}
		return json.Unmarshal(body, &e) == nil && e.CustomCode == "unsupported_chain"
	}
	return false
}

func isLocalChain(chainID string) bool {
	localChains := map[string]bool{
		"31337": true, // Hardhat/Anvil
		"1337":  true, // Ganache
		"1001":  true, // Local zkEVM
		"1002":  true, // Local zkEVM
		"1003":  true, // Local zkEVM
	}
	return localChains[chainID]
}

func (s *Server) invalidateContract(address string) {
	if c, ok := s.provider.(ContractCacheInvalidator); ok {
		c.InvalidateContract(address)
	}
}

func (s *Server) handleVerifyContract(w http.ResponseWriter, r *http.Request) {
	if s.verifier == nil {
		http.Error(w, "local verification not configured (solc not available)", http.StatusServiceUnavailable)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	result, err := s.verifier.VerifyFromJSON(r.Context(), body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if result != nil && result.Success {
		s.invalidateContract(result.Address)
	}

	writeJSON(w, result)
}

func (s *Server) handleVerifyStandardJSON(w http.ResponseWriter, r *http.Request) {
	if s.verifier == nil {
		http.Error(w, "local verification not configured (solc not available)", http.StatusServiceUnavailable)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}

	result, err := s.verifier.VerifyStandardJSON(r.Context(), body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if result != nil && result.Success {
		s.invalidateContract(result.Address)
	}

	writeJSON(w, result)
}

func (s *Server) handleListCompilers(w http.ResponseWriter, r *http.Request) {
	if s.verifier == nil {
		writeJSON(w, map[string]any{
			"versions": []string{},
			"message":  "local verification not configured",
		})
		return
	}

	versions := s.verifier.ListCompilers()
	writeJSON(w, map[string]any{
		"versions": versions,
	})
}

func (s *Server) handleCheckSourcify(w http.ResponseWriter, r *http.Request) {
	address := chi.URLParam(r, "address")
	if !common.IsHexAddress(address) {
		http.Error(w, "invalid address", http.StatusBadRequest)
		return
	}
	address = common.HexToAddress(address).Hex()

	chainIDStr := r.URL.Query().Get("chainId")
	if chainIDStr == "" {
		// Use the explorer's own chain ID from RPC
		chainID, err := s.provider.GetChainID(r.Context())
		if err == nil && chainID > 0 {
			chainIDStr = strconv.FormatUint(chainID, 10)
		} else {
			chainIDStr = "1"
		}
	}

	if isLocalChain(chainIDStr) {
		contract, err := s.provider.GetContract(r.Context(), address)
		if err != nil {
			http.Error(w, "failed to check contract: "+err.Error(), http.StatusInternalServerError)
			return
		}

		isVerified := contract != nil && contract.IsVerified
		status := "not verified"
		if isVerified {
			status = "local"
		}

		writeJSON(w, map[string]any{
			"address":    address,
			"chainId":    chainIDStr,
			"isVerified": isVerified,
			"status":     status,
		})
		return
	}

	// Validate chainIDStr to prevent SSRF
	if _, err := strconv.ParseUint(chainIDStr, 10, 64); err != nil {
		http.Error(w, "invalid chainId", http.StatusBadRequest)
		return
	}

	url := fmt.Sprintf("%s/v2/contract/%s/%s", s.sourcifyBase(), chainIDStr, address)
	resp, err := s.sourcifyClient().Get(url)
	if err != nil {
		http.Error(w, "failed to check Sourcify: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		http.Error(w, "failed to read Sourcify response: "+err.Error(), http.StatusBadGateway)
		return
	}

	isVerified := false
	status := "not verified"
	switch {
	case sourcifyNotVerified(resp.StatusCode, body):
	case resp.StatusCode != http.StatusOK:
		http.Error(w, fmt.Sprintf("Sourcify returned HTTP %d", resp.StatusCode), http.StatusBadGateway)
		return
	default:
		var result struct {
			Match string `json:"match"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			http.Error(w, "failed to parse Sourcify response: "+err.Error(), http.StatusInternalServerError)
			return
		}
		switch result.Match {
		case "exact_match":
			isVerified, status = true, "perfect"
		case "match":
			isVerified, status = true, "partial"
		}
	}

	writeJSON(w, map[string]any{
		"address":    address,
		"chainId":    chainIDStr,
		"isVerified": isVerified,
		"status":     status,
	})
}

// --- Charts ---

// GetChartLineDefinitions returns all available chart line definitions.
func GetChartLineDefinitions() []types.ChartLineInfo {
	return chartLineDefinitions
}

// GetChartLineInfoMap returns a map of chart ID to ChartLineInfo.
func GetChartLineInfoMap() map[string]types.ChartLineInfo {
	return chartLineInfoMap()
}

// ExtractChartDataPoints maps daily stats to chart data points for the given chart ID.
func ExtractChartDataPoints(id string, stats []types.DailyStats) []types.ChartDataPoint {
	return extractChartDataPoints(id, stats)
}

// computeTotalPages returns ceil(total/pageSize). BUG-1: the previous inline
// form `int(total)/pageSize` narrowed an int64 total to platform int BEFORE
// dividing, truncating (and possibly going negative) on 32-bit builds for a
// total above math.MaxInt32 — leaving TotalPages inconsistent with the int64
// Total in the same envelope. Doing the division in int64 and narrowing only
// the small quotient is platform-independent. pageSize<=0 yields 0 (handlers
// clamp it; this is a defensive guard against divide-by-zero).
func computeTotalPages(total int64, pageSize int) int {
	if pageSize <= 0 || total <= 0 {
		return 0
	}
	ps := int64(pageSize)
	pages := total / ps
	if total%ps != 0 {
		pages++
	}
	return int(pages)
}

var chartLineDefinitions = []types.ChartLineInfo{
	{ID: "active_accounts", Title: "Active accounts", Description: "Daily number of active addresses", Section: "accounts"},
	{ID: "new_accounts", Title: "New accounts", Description: "Daily number of new addresses", Section: "accounts"},
	{ID: "accounts_growth", Title: "Accounts growth", Description: "Cumulative number of addresses", Section: "accounts"},
	{ID: "new_txns", Title: "New transactions", Description: "Daily number of transactions", Section: "transactions"},
	{ID: "txns_growth", Title: "Transactions growth", Description: "Cumulative number of transactions", Section: "transactions"},
	{ID: "avg_txn_fee", Title: "Average transaction fee", Description: "Daily average gas price in Gwei", Units: "Gwei", Section: "transactions"},
	{ID: "txns_success_rate", Title: "Transaction success rate", Description: "Daily transaction success rate", Units: "%", Section: "transactions"},
	{ID: "new_blocks", Title: "New blocks", Description: "Daily number of new blocks", Section: "blocks"},
	{ID: "avg_block_size", Title: "Average block size", Description: "Daily average block size in bytes", Units: "bytes", Section: "blocks"},
	{ID: "avg_block_time", Title: "Average block time", Description: "Daily average block time in seconds", Units: "s", Section: "blocks"},
	{ID: "avg_gas_price", Title: "Average gas price", Description: "Daily average gas price in Gwei", Units: "Gwei", Section: "gas"},
	{ID: "avg_gas_used", Title: "Average gas used per block", Description: "Daily average gas used per block", Section: "gas"},
	{ID: "gas_used_growth", Title: "Gas used growth", Description: "Cumulative gas used", Section: "gas"},
	{ID: "new_contracts", Title: "New contracts", Description: "Daily number of new verified contracts", Section: "contracts"},
	{ID: "contracts_growth", Title: "Contracts growth", Description: "Cumulative number of contracts", Section: "contracts"},
	{ID: "new_token_transfers", Title: "New token transfers", Description: "Daily number of token transfers", Section: "tokens"},
}

func chartLineInfoMap() map[string]types.ChartLineInfo {
	m := make(map[string]types.ChartLineInfo, len(chartLineDefinitions))
	for _, info := range chartLineDefinitions {
		m[info.ID] = info
	}
	return m
}

func extractChartDataPoints(id string, stats []types.DailyStats) []types.ChartDataPoint {
	points := make([]types.ChartDataPoint, 0, len(stats))
	var cumulativeGas float64
	for _, s := range stats {
		var val float64
		switch id {
		case "active_accounts":
			val = float64(s.ActiveAddresses)
		case "new_accounts":
			val = float64(s.NewAddresses)
		case "accounts_growth":
			val = float64(s.CumulativeAddresses)
		case "new_txns":
			val = float64(s.TotalTransactions)
		case "txns_growth":
			val = float64(s.CumulativeTransactions)
		case "avg_txn_fee":
			val = float64(s.AvgGasPrice) / 1e9
		case "txns_success_rate":
			if s.TotalTransactions > 0 {
				val = float64(s.SuccessfulTxs) / float64(s.TotalTransactions) * 100
			}
		case "new_blocks":
			val = float64(s.TotalBlocks)
		case "avg_block_size":
			val = float64(s.AvgBlockSize)
		case "avg_block_time":
			val = s.AvgBlockTime
		case "avg_gas_price":
			val = float64(s.AvgGasPrice) / 1e9
		case "avg_gas_used":
			if s.TotalBlocks > 0 {
				val = float64(s.TotalGasUsed) / float64(s.TotalBlocks)
			}
		case "gas_used_growth":
			cumulativeGas += float64(s.TotalGasUsed)
			val = cumulativeGas
		case "new_contracts":
			val = float64(s.NewContracts)
		case "contracts_growth":
			val = float64(s.CumulativeContracts)
		case "new_token_transfers":
			val = float64(s.TokenTransferCount)
		}
		points = append(points, types.ChartDataPoint{Date: s.Date, Value: val})
	}
	return points
}

func (s *Server) handleGetChartLines(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, chartLineDefinitions)
}

func (s *Server) handleGetChartLine(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")

	infoMap := chartLineInfoMap()
	info, ok := infoMap[id]
	if !ok {
		http.Error(w, "unknown chart id", http.StatusNotFound)
		return
	}

	from, to := parseChartDateRange(r)

	stats, err := s.provider.GetDailyStats(r.Context(), from, to)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	points := extractChartDataPoints(id, stats)

	writeJSON(w, types.ChartLineResponse{
		Info:  info,
		Chart: points,
	})
}

func (s *Server) handleGetChartCounters(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	yesterday := today.AddDate(0, 0, -1)

	stats, err := s.provider.GetDailyStats(r.Context(), yesterday, today)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	counters := map[string]any{
		"totalTransactions":   int64(0),
		"totalAddresses":      int64(0),
		"totalContracts":      int64(0),
		"todayTransactions":   0,
		"todayBlocks":         0,
		"todayTokenTransfers": 0,
		"averageBlockTime":    0.0,
	}

	for _, s := range stats {
		if s.Date == today.Format("2006-01-02") {
			counters["todayTransactions"] = s.TotalTransactions
			counters["todayBlocks"] = s.TotalBlocks
			counters["todayTokenTransfers"] = s.TokenTransferCount
			counters["averageBlockTime"] = s.AvgBlockTime
			counters["totalTransactions"] = s.CumulativeTransactions
			counters["totalAddresses"] = s.CumulativeAddresses
			counters["totalContracts"] = s.CumulativeContracts
		} else if s.Date == yesterday.Format("2006-01-02") {
			// Use yesterday's cumulative as fallback if today not yet computed
			if counters["totalTransactions"] == int64(0) {
				counters["totalTransactions"] = s.CumulativeTransactions
				counters["totalAddresses"] = s.CumulativeAddresses
				counters["totalContracts"] = s.CumulativeContracts
			}
		}
	}

	writeJSON(w, counters)
}

func parseChartDateRange(r *http.Request) (time.Time, time.Time) {
	now := time.Now().UTC()
	to := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := to.AddDate(0, 0, -30)

	if f := r.URL.Query().Get("from"); f != "" {
		if parsed, err := time.Parse("2006-01-02", f); err == nil {
			from = parsed
		}
	}
	if t := r.URL.Query().Get("to"); t != "" {
		if parsed, err := time.Parse("2006-01-02", t); err == nil {
			to = parsed
		}
	}
	return from, to
}
