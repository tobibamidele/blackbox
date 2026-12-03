package detect

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/tobibamidele/blackbox/internal/store"
)

// detectSellPressure looks at who sold and how concentrated and bursty the selling was. It runs over
// the deepest crash if one was found (peak to trough), otherwise over the whole window. Anomalous trades
// flagged by CoinGecko are excluded and counted. It reports wallet addresses as facts and never infers identity.
func detectSellPressure(ev Evidence, crash *Finding) ([]Finding, []Skipped) {
	switch ev.Sources["trades"] {
	case "failed":
		return nil, []Skipped{{KindSellPressure, "trades could not be fetched"}}
	}
	from, to := ev.From, ev.To
	scope := "the window"
	if crash != nil {
		from, to, scope = crash.Start, crash.End.Add(ev.WindowTF.Step), "the crash"
	}
	var ts []store.Trade
	anomalous := 0
	for _, t := range ev.Trades {
		if t.TS.Before(from) || t.TS.After(to) {
			continue
		}
		if t.Anomalous {
			anomalous++
			continue
		}
		ts = append(ts, t)
	}
	if len(ts) < 20 {
		return nil, []Skipped{{KindSellPressure, fmt.Sprintf("only %d trades during %s (need at least 20)", len(ts), scope)}}
	}

	var buy, sell float64
	byWallet := map[string]float64{}
	buckets := map[int64]float64{} // 5 minute sell volume
	var sells []store.Trade
	for _, t := range ts {
		if t.Side == "sell" {
			sell += t.VolumeUSD
			byWallet[t.Wallet] += t.VolumeUSD
			buckets[t.TS.Truncate(5*time.Minute).Unix()] += t.VolumeUSD
			sells = append(sells, t)
		} else {
			buy += t.VolumeUSD
		}
	}
	if buy+sell <= 0 || sell <= 0 {
		return nil, []Skipped{{KindSellPressure, "no sell volume in range"}}
	}
	imbalance := (sell - buy) / (sell + buy)

	type ws struct {
		Wallet string
		USD    float64
	}
	var wallets []ws
	for w, v := range byWallet {
		wallets = append(wallets, ws{w, v})
	}
	sort.Slice(wallets, func(i, j int) bool {
		if wallets[i].USD != wallets[j].USD {
			return wallets[i].USD > wallets[j].USD
		}
		return wallets[i].Wallet < wallets[j].Wallet
	})
	top5 := 0.0
	top := []map[string]any{}
	for i := 0; i < len(wallets) && i < 5; i++ {
		top5 += wallets[i].USD
		top = append(top, map[string]any{"wallet": wallets[i].Wallet, "sell_usd": round(wallets[i].USD)})
	}
	top5Share := top5 / sell

	var vols []float64
	maxB := 0.0
	for _, v := range buckets {
		vols = append(vols, v)
		maxB = math.Max(maxB, v)
	}
	burst := 0.0
	if len(vols) >= 3 {
		burst = maxB / math.Max(median(vols), 1)
	}

	if !(imbalance >= 0.6 || (imbalance >= 0.3 && (top5Share >= 0.5 || burst >= 5))) {
		return nil, []Skipped{{KindSellPressure, fmt.Sprintf("sell/buy imbalance %.2f, top-5 sellers %s of sell volume, burst %.1fx: below thresholds", imbalance, pct(top5Share), burst)}}
	}
	sort.Slice(sells, func(i, j int) bool {
		if sells[i].VolumeUSD != sells[j].VolumeUSD {
			return sells[i].VolumeUSD > sells[j].VolumeUSD
		}
		return sells[i].ID < sells[j].ID
	})
	var obs []string
	for i := 0; i < len(sells) && i < 10; i++ {
		obs = append(obs, tradeRef(sells[i].ID))
	}
	f := finding(KindSellPressure, from, to, imbalance, true,
		fmt.Sprintf("During %s, %s was sold against %s bought (imbalance %.2f). The 5 largest selling wallets account for %s of sell volume.",
			scope, usd(sell), usd(buy), imbalance, pct(top5Share)),
		map[string]any{
			"scope": scope, "buy_usd": round(buy), "sell_usd": round(sell), "imbalance": round(imbalance), "trades": len(ts),
			"sell_wallets": len(byWallet), "top5_sell_share": round(top5Share), "top_sellers": top,
			"burst_multiple": round(burst), "anomalous_excluded": anomalous,
		}, obs)
	return []Finding{f}, nil
}
