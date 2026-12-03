package cg

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- pools ---------------------------------------------------------------------------------

// PoolInfo is a pool normalised from GeckoTerminal's JSON:API envelope.
type PoolInfo struct {
	Address    string
	Name       string
	Dex        string
	BaseMint   string
	QuoteMint  string
	BaseSymbol string
	BaseName   string
	BaseDec    int
	CreatedAt  time.Time // zero if unknown

	PriceUSD       Flt
	ReserveUSD     Flt
	FDVUSD         Flt
	MarketCapUSD   Flt
	Vol24h         Flt
	PriceChange24h Flt
	LockedLiqPct   Flt

	Buys24h, Sells24h, Buyers24h, Sellers24h int
}

type rel struct {
	Data struct {
		ID string `json:"id"`
	} `json:"data"`
}

type poolDoc struct {
	ID         string `json:"id"`
	Attributes struct {
		Address       string           `json:"address"`
		Name          string           `json:"name"`
		PoolCreatedAt string           `json:"pool_created_at"`
		BasePrice     Flt              `json:"base_token_price_usd"`
		Reserve       Flt              `json:"reserve_in_usd"`
		FDV           Flt              `json:"fdv_usd"`
		MarketCap     Flt              `json:"market_cap_usd"`
		Volume        map[string]Flt   `json:"volume_usd"`
		PriceChange   map[string]Flt   `json:"price_change_percentage"`
		Transactions  map[string]txWin `json:"transactions"`
		LockedLiq     Flt              `json:"locked_liquidity_percentage"`
	} `json:"attributes"`
	Relationships struct {
		Base  rel `json:"base_token"`
		Quote rel `json:"quote_token"`
		Dex   rel `json:"dex"`
	} `json:"relationships"`
}

type txWin struct {
	Buys    int `json:"buys"`
	Sells   int `json:"sells"`
	Buyers  int `json:"buyers"`
	Sellers int `json:"sellers"`
}

type includedDoc struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Attributes struct {
		Address  string `json:"address"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals int    `json:"decimals"`
	} `json:"attributes"`
}

// decodePools handles both single-pool (data is an object) and list (data is an array) responses.
func decodePools(body []byte, network string) ([]PoolInfo, error) {
	var env struct {
		Data     json.RawMessage `json:"data"`
		Included []includedDoc   `json:"included"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("decode pools: %w", err)
	}
	var docs []poolDoc
	data := bytes.TrimSpace(env.Data)
	switch {
	case len(data) == 0 || string(data) == "null":
		return nil, nil
	case data[0] == '[':
		if err := json.Unmarshal(data, &docs); err != nil {
			return nil, fmt.Errorf("decode pools: %w", err)
		}
	default:
		var d poolDoc
		if err := json.Unmarshal(data, &d); err != nil {
			return nil, fmt.Errorf("decode pool: %w", err)
		}
		docs = []poolDoc{d}
	}
	inc := map[string]includedDoc{}
	for _, i := range env.Included {
		inc[i.ID] = i
	}
	prefix := network + "_"
	out := make([]PoolInfo, 0, len(docs))
	for _, d := range docs {
		a := d.Attributes
		p := PoolInfo{
			Address:        firstNonEmpty(a.Address, strings.TrimPrefix(d.ID, prefix)),
			Name:           a.Name,
			Dex:            d.Relationships.Dex.Data.ID,
			BaseMint:       strings.TrimPrefix(d.Relationships.Base.Data.ID, prefix),
			QuoteMint:      strings.TrimPrefix(d.Relationships.Quote.Data.ID, prefix),
			PriceUSD:       a.BasePrice,
			ReserveUSD:     a.Reserve,
			FDVUSD:         a.FDV,
			MarketCapUSD:   a.MarketCap,
			Vol24h:         a.Volume["h24"],
			PriceChange24h: a.PriceChange["h24"],
			LockedLiqPct:   a.LockedLiq,
		}
		if t, err := time.Parse(time.RFC3339, a.PoolCreatedAt); err == nil {
			p.CreatedAt = t
		}
		if w, ok := a.Transactions["h24"]; ok {
			p.Buys24h, p.Sells24h, p.Buyers24h, p.Sellers24h = w.Buys, w.Sells, w.Buyers, w.Sellers
		}
		if t, ok := inc[d.Relationships.Base.Data.ID]; ok {
			p.BaseSymbol, p.BaseName, p.BaseDec = t.Attributes.Symbol, t.Attributes.Name, t.Attributes.Decimals
		}
		out = append(out, p)
	}
	return out, nil
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

var includeAll = url.Values{"include": {"base_token,quote_token,dex"}}

// Pool returns one pool with its base token metadata.
func (c *Client) Pool(ctx context.Context, network, addr string) (*PoolInfo, error) {
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools/%s", network, url.PathEscape(addr)), includeAll)
	if err != nil {
		return nil, err
	}
	ps, err := decodePools(b, network)
	if err != nil {
		return nil, err
	}
	if len(ps) == 0 {
		return nil, &APIError{Status: 404, Path: "pool " + addr, Body: "empty response"}
	}
	return &ps[0], nil
}

// Pools fetches up to 50 pools in one call (Analyst plan). Used by the watchtower so that
// polling many pools costs one credit per 50 pools instead of one per pool.
func (c *Client) Pools(ctx context.Context, network string, addrs []string) ([]PoolInfo, error) {
	if len(addrs) == 0 {
		return nil, nil
	}
	if len(addrs) > 50 {
		return nil, fmt.Errorf("cg: Pools takes at most 50 addresses, got %d", len(addrs))
	}
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools/multi/%s", network, url.PathEscape(strings.Join(addrs, ","))), nil)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// SearchPools searches pools by name, symbol or address on one network.
func (c *Client) SearchPools(ctx context.Context, network, query string) ([]PoolInfo, error) {
	q := url.Values{"query": {query}, "network": {network}, "include": includeAll["include"]}
	b, err := c.getBody(ctx, "/onchain/search/pools", q)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// TrendingPools lists the network's trending pools.
func (c *Client) TrendingPools(ctx context.Context, network string) ([]PoolInfo, error) {
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/trending_pools", network), includeAll)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// NewPools lists the network's most recently created pools (page 1 is newest).
func (c *Client) NewPools(ctx context.Context, network string, page int) ([]PoolInfo, error) {
	q := url.Values{"include": includeAll["include"], "page": {strconv.Itoa(page)}}
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/new_pools", network), q)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// TopPools lists the network's pools by 24h volume (page 1 is highest).
func (c *Client) TopPools(ctx context.Context, network string, page int) ([]PoolInfo, error) {
	q := url.Values{"include": includeAll["include"], "page": {strconv.Itoa(page)}, "sort": {"h24_volume_usd_desc"}}
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools", network), q)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// TokenPools lists a token's pools ordered by liquidity-weighted volume.
func (c *Client) TokenPools(ctx context.Context, network, mint string) ([]PoolInfo, error) {
	q := url.Values{"include": includeAll["include"], "sort": {"h24_volume_usd_liquidity_desc"}}
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/tokens/%s/pools", network, url.PathEscape(mint)), q)
	if err != nil {
		return nil, err
	}
	return decodePools(b, network)
}

// ---- OHLCV ---------------------------------------------------------------------------------

// Candle is one OHLCV bucket; Volume is USD.
type Candle struct {
	TS         time.Time
	O, H, L, C float64
	V          float64
}

// OHLCVPage fetches a single page of candles ending at or before `before` (unix seconds, 0 = now).
// CoinGecko returns newest first; the result is returned oldest first.
func (c *Client) OHLCVPage(ctx context.Context, network, pool, timeframe string, aggregate int, before int64, limit int) ([]Candle, error) {
	q := url.Values{
		"aggregate": {strconv.Itoa(aggregate)},
		"limit":     {strconv.Itoa(limit)},
		"currency":  {"usd"},
		"token":     {"base"},
	}
	if before > 0 {
		q.Set("before_timestamp", strconv.FormatInt(before, 10))
	}
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools/%s/ohlcv/%s", network, url.PathEscape(pool), timeframe), q)
	if err != nil {
		return nil, err
	}
	var env struct {
		Data struct {
			Attributes struct {
				List [][]float64 `json:"ohlcv_list"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("decode ohlcv: %w", err)
	}
	out := make([]Candle, 0, len(env.Data.Attributes.List))
	for _, r := range env.Data.Attributes.List {
		if len(r) < 6 {
			continue
		}
		out = append(out, Candle{TS: time.Unix(int64(r[0]), 0).UTC(), O: r[1], H: r[2], L: r[3], C: r[4], V: r[5]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TS.Before(out[j].TS) })
	return out, nil
}

// OHLCVRange pages backwards from `to` until `from` is covered or history runs out, and returns
// candles within [from, to] oldest first with duplicates removed. Intervals with no swaps have
// no candle (we never request include_empty_intervals), so gaps are meaningful.
func (c *Client) OHLCVRange(ctx context.Context, network, pool, timeframe string, aggregate int, from, to time.Time) ([]Candle, error) {
	const pageSize = 1000
	seen := map[int64]bool{}
	var all []Candle
	before := to.Unix()
	for {
		page, err := c.OHLCVPage(ctx, network, pool, timeframe, aggregate, before, pageSize)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		for _, k := range page {
			if !seen[k.TS.Unix()] && !k.TS.Before(from) && !k.TS.After(to) {
				seen[k.TS.Unix()] = true
				all = append(all, k)
			}
		}
		oldest := page[0].TS
		// Stop once we have passed the start of the range, or a short page says history ended.
		if !oldest.After(from) || len(page) < pageSize {
			break
		}
		before = oldest.Unix() - 1
	}
	sort.Slice(all, func(i, j int) bool { return all[i].TS.Before(all[j].TS) })
	return all, nil
}

// ---- trades --------------------------------------------------------------------------------

// Trade is a swap in a pool normalised to the base token's viewpoint.
type Trade struct {
	ID         string
	TS         time.Time
	Block      int64
	TxHash     string
	Wallet     string
	Side       string // buy | sell of the base token
	VolumeUSD  float64
	PriceUSD   float64 // base token price in USD
	BaseAmount float64
	Anomalous  bool
}

type tradeDoc struct {
	ID         string `json:"id"`
	Attributes struct {
		Block      int64  `json:"block_number"`
		TxHash     string `json:"tx_hash"`
		From       string `json:"tx_from_address"`
		FromAmount Flt    `json:"from_token_amount"`
		ToAmount   Flt    `json:"to_token_amount"`
		PriceFrom  Flt    `json:"price_from_in_usd"`
		PriceTo    Flt    `json:"price_to_in_usd"`
		Timestamp  string `json:"block_timestamp"`
		Kind       string `json:"kind"`
		Volume     Flt    `json:"volume_in_usd"`
		Anomalous  bool   `json:"is_anomalous"`
	} `json:"attributes"`
}

// TradesRange streams every trade in [from, to] to fn, one page at a time. The range is split
// into windows of at most 29 days (the endpoint limit is 30) and each window is cursor-paged.
// Anomalous trades are included and flagged so detectors can choose to exclude them.
//
// We request token=base, so kind=buy means the base token was bought: the trade's base amount
// and price are the "to" side for a buy and the "from" side for a sell. If the probe shows
// otherwise for some pools, this is the single place to adjust.
func (c *Client) TradesRange(ctx context.Context, network, pool string, from, to time.Time, fn func([]Trade) error) error {
	if now := time.Now(); to.After(now) {
		to = now
	}
	const window = 29 * 24 * time.Hour
	for start := from; start.Before(to); start = start.Add(window) {
		end := start.Add(window)
		if end.After(to) {
			end = to
		}
		cursor := ""
		for {
			q := url.Values{
				// Minute precision is what the endpoint accepts reliably; we over-fetch by up to a
				// minute at each edge and the database stores exact timestamps.
				"from":              {start.UTC().Truncate(time.Minute).Format("2006-01-02T15:04")},
				"to":                {end.UTC().Add(time.Minute).Truncate(time.Minute).Format("2006-01-02T15:04")},
				"token":             {"base"},
				"per_page":          {"300"},
				"include_anomalous": {"true"},
			}
			if cursor != "" {
				q.Set("cursor", cursor)
			}
			b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools/%s/trades/range", network, url.PathEscape(pool)), q)
			if err != nil {
				return err
			}
			var env struct {
				Data []tradeDoc `json:"data"`
				Meta struct {
					NextCursor string `json:"next_cursor"`
				} `json:"meta"`
			}
			if err := json.Unmarshal(b, &env); err != nil {
				return fmt.Errorf("decode trades: %w", err)
			}
			page := make([]Trade, 0, len(env.Data))
			for _, d := range env.Data {
				a := d.Attributes
				ts, err := time.Parse(time.RFC3339, a.Timestamp)
				if err != nil {
					continue
				}
				t := Trade{ID: d.ID, TS: ts.UTC(), Block: a.Block, TxHash: a.TxHash, Wallet: a.From, Side: a.Kind, VolumeUSD: a.Volume.V, Anomalous: a.Anomalous}
				if a.Kind == "buy" {
					t.PriceUSD, t.BaseAmount = a.PriceTo.V, a.ToAmount.V
				} else {
					t.PriceUSD, t.BaseAmount = a.PriceFrom.V, a.FromAmount.V
				}
				page = append(page, t)
			}
			if len(page) > 0 {
				if err := fn(page); err != nil {
					return err
				}
			}
			if env.Meta.NextCursor == "" || len(env.Data) == 0 {
				break
			}
			cursor = env.Meta.NextCursor
		}
	}
	return nil
}

// ---- liquidity events ----------------------------------------------------------------------

// LiquidityEvent is an add/remove liquidity transaction. Raw holds the full attributes object.
type LiquidityEvent struct {
	ID        string
	TS        time.Time
	Block     int64
	TxHash    string
	Wallet    string
	Kind      string // add | remove
	VolumeUSD float64
	Raw       json.RawMessage
}

// LiquidityEvents streams liquidity events newest first to fn until it passes `since`, history ends,
// or fn returns an error. Only some Solana DEXes (PumpSwap, Meteora DAMM v2) are supported; other pools
// yield an *APIError with Status 400, which callers treat as "unsupported", not a failure.
func (c *Client) LiquidityEvents(ctx context.Context, network, pool string, since time.Time, fn func([]LiquidityEvent) error) error {
	cursor := ""
	for page := 0; page < 400; page++ {
		q := url.Values{"per_page": {"50"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/pools/%s/liquidity_events", network, url.PathEscape(pool)), q)
		if err != nil {
			return err
		}
		var env struct {
			Data []struct {
				ID         string          `json:"id"`
				Attributes json.RawMessage `json:"attributes"`
			} `json:"data"`
			Meta struct {
				NextCursor string `json:"next_cursor"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(b, &env); err != nil {
			return fmt.Errorf("decode liquidity events: %w", err)
		}
		var evs []LiquidityEvent
		reachedSince := false
		for _, d := range env.Data {
			var a struct {
				Block     int64  `json:"block_number"`
				TxHash    string `json:"tx_hash"`
				From      string `json:"tx_from_address"`
				Timestamp string `json:"block_timestamp"`
				Kind      string `json:"kind"`
				Volume    Flt    `json:"volume_in_usd"`
			}
			if err := json.Unmarshal(d.Attributes, &a); err != nil {
				continue
			}
			ts, err := time.Parse(time.RFC3339, a.Timestamp)
			if err != nil {
				continue
			}
			if ts.Before(since) {
				reachedSince = true
				continue
			}
			evs = append(evs, LiquidityEvent{ID: d.ID, TS: ts.UTC(), Block: a.Block, TxHash: a.TxHash, Wallet: a.From, Kind: a.Kind, VolumeUSD: a.Volume.V, Raw: d.Attributes})
		}
		if len(evs) > 0 {
			if err := fn(evs); err != nil {
				return err
			}
		}
		if reachedSince || env.Meta.NextCursor == "" || len(env.Data) == 0 {
			return nil
		}
		cursor = env.Meta.NextCursor
	}
	return nil
}

// ---- tokens and holders --------------------------------------------------------------------

// TokenInfo is token metadata and security flags. Raw is the full attributes object.
type TokenInfo struct {
	Mint         string
	Symbol, Name string
	Decimals     int
	HoldersCount int64
	Top10Pct     Flt
	Raw          json.RawMessage
}

// TokenInfo fetches /tokens/{mint}/info.
func (c *Client) TokenInfo(ctx context.Context, network, mint string) (*TokenInfo, error) {
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/tokens/%s/info", network, url.PathEscape(mint)), nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Data struct {
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("decode token info: %w", err)
	}
	var a struct {
		Address  string `json:"address"`
		Name     string `json:"name"`
		Symbol   string `json:"symbol"`
		Decimals int    `json:"decimals"`
		Holders  struct {
			Count        int64 `json:"count"`
			Distribution struct {
				Top10 Flt `json:"top_10"`
			} `json:"distribution_percentage"`
		} `json:"holders"`
	}
	if err := json.Unmarshal(env.Data.Attributes, &a); err != nil {
		return nil, fmt.Errorf("decode token info attributes: %w", err)
	}
	return &TokenInfo{Mint: firstNonEmpty(a.Address, mint), Symbol: a.Symbol, Name: a.Name, Decimals: a.Decimals,
		HoldersCount: a.Holders.Count, Top10Pct: a.Holders.Distribution.Top10, Raw: env.Data.Attributes}, nil
}

// Holder is one row of the top holders list.
type Holder struct {
	Rank       int    `json:"rank"`
	Address    string `json:"address"`
	Amount     Flt    `json:"amount"`
	Percentage Flt    `json:"percentage"`
	ValueUSD   Flt    `json:"value"`
}

// TopHolders returns the current top holders (max 40 on Solana) and the raw attributes object.
func (c *Client) TopHolders(ctx context.Context, network, mint string) ([]Holder, json.RawMessage, error) {
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/tokens/%s/top_holders", network, url.PathEscape(mint)), url.Values{"holders": {"40"}})
	if err != nil {
		return nil, nil, err
	}
	var env struct {
		Data struct {
			Attributes struct {
				Holders []Holder `json:"holders"`
			} `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, nil, fmt.Errorf("decode top holders: %w", err)
	}
	raw, _ := json.Marshal(env.Data.Attributes)
	return env.Data.Attributes.Holders, raw, nil
}

// HoldersChart returns the historical holder-count chart for 7, 30 or "max" days as the raw
// attributes object. Its exact shape is recorded by the probe before any detector parses it.
func (c *Client) HoldersChart(ctx context.Context, network, mint, days string) (json.RawMessage, error) {
	b, err := c.getBody(ctx, fmt.Sprintf("/onchain/networks/%s/tokens/%s/holders_chart", network, url.PathEscape(mint)), url.Values{"days": {days}})
	if err != nil {
		return nil, err
	}
	var env struct {
		Data struct {
			Attributes json.RawMessage `json:"attributes"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("decode holders chart: %w", err)
	}
	return env.Data.Attributes, nil
}

// ---- benchmark and account -----------------------------------------------------------------

// PricePoint is a timestamped price.
type PricePoint struct {
	TS    time.Time
	Price float64
}

// SolPrices returns SOL/USD prices in [from, to]; CoinGecko picks the granularity from the range
// (5-minute under a day, hourly up to 90 days).
func (c *Client) SolPrices(ctx context.Context, from, to time.Time) ([]PricePoint, error) {
	q := url.Values{"vs_currency": {"usd"}, "from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(to.Unix(), 10)}}
	b, err := c.getBody(ctx, "/coins/solana/market_chart/range", q)
	if err != nil {
		return nil, err
	}
	var env struct {
		Prices [][]float64 `json:"prices"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return nil, fmt.Errorf("decode sol prices: %w", err)
	}
	out := make([]PricePoint, 0, len(env.Prices))
	for _, p := range env.Prices {
		if len(p) == 2 {
			out = append(out, PricePoint{TS: time.UnixMilli(int64(p[0])).UTC(), Price: p[1]})
		}
	}
	return out, nil
}

// Key returns the account's plan, rate limit and credit usage (GET /key).
func (c *Client) Key(ctx context.Context) (json.RawMessage, error) {
	return c.getBody(ctx, "/key", nil)
}
