package investigate

import (
	"encoding/json"
	"fmt"
	"sort"

	"github.com/tobibamidele/blackbox/internal/canonjson"
	"github.com/tobibamidele/blackbox/internal/detect"
	"github.com/tobibamidele/blackbox/internal/ingest"
	"github.com/tobibamidele/blackbox/internal/store"
)

// BundleSchema versions the bundle layout. It is part of the hashed content.
const BundleSchema = "blackbox.bundle/1"

// Bundle is the evidence package an investigation commits to. Its canonical JSON (RFC 8785) hashed
// with SHA-256 is what gets published on Solana. It holds the findings, the digest of every
// evidence table and the full rows that findings cite, so a third party can recompute every
// finding from CoinGecko data and compare hashes.
type Bundle struct {
	Schema          string                           `json:"schema"`
	Network         string                           `json:"network"`
	Pool            string                           `json:"pool"`
	PoolName        string                           `json:"pool_name"`
	Dex             string                           `json:"dex"`
	TokenMint       string                           `json:"token_mint"`
	WindowFrom      int64                            `json:"window_from"`
	WindowTo        int64                            `json:"window_to"`
	WindowTF        string                           `json:"window_tf"`
	DetectorVersion string                           `json:"detector_version"`
	Sources         map[string]ingest.SourceCoverage `json:"sources"`
	Datasets        map[string]Dataset               `json:"datasets"`
	Findings        []detect.Finding                 `json:"findings"`
	Episodes        []detect.Episode                 `json:"episodes"`
	Skipped         []detect.Skipped                 `json:"skipped"`
	Observations    []Obs                            `json:"observations"`
}

// BuildBundle assembles the bundle and returns its canonical bytes and SHA-256.
func BuildBundle(network string, l *Loaded, res detect.Result) (canonical []byte, hash [32]byte, err error) {
	ds, err := l.Datasets()
	if err != nil {
		return nil, hash, err
	}
	var refs []string
	for _, f := range res.Findings {
		refs = append(refs, f.Observations...)
	}
	sort.Strings(refs)
	obs, _ := l.Resolve(uniqSorted(refs))
	if obs == nil {
		obs = []Obs{}
	}
	ev := l.Evidence
	b := Bundle{
		Schema: BundleSchema, Network: network, Pool: ev.Pool.Address, PoolName: ev.Pool.Name, Dex: ev.Pool.Dex, TokenMint: ev.Pool.TokenMint,
		WindowFrom: ev.From.Unix(), WindowTo: ev.To.Unix(), WindowTF: ev.WindowTF.Name, DetectorVersion: res.Version,
		Sources: l.Coverage.Sources, Datasets: ds, Findings: res.Findings, Episodes: res.Episodes, Skipped: res.Skipped, Observations: obs,
	}
	if b.Sources == nil {
		b.Sources = map[string]ingest.SourceCoverage{}
	}
	canonical, err = canonjson.Marshal(b)
	if err != nil {
		return nil, hash, fmt.Errorf("canonicalize bundle: %w", err)
	}
	return canonical, canonjson.Hash(canonical), nil
}

func uniqSorted(ss []string) []string {
	out := ss[:0:0]
	for i, s := range ss {
		if i == 0 || s != ss[i-1] {
			out = append(out, s)
		}
	}
	return out
}

// CanonicalFromStored re-canonicalizes a stored bundle (jsonb does not preserve key order or number
// text) and checks it still hashes to the recorded hash.
func CanonicalFromStored(inv *store.Investigation) ([]byte, error) {
	if len(inv.Bundle) == 0 {
		return nil, store.ErrNotFound
	}
	c, err := canonjson.Canonicalize(json.RawMessage(inv.Bundle))
	if err != nil {
		return nil, err
	}
	if h := canonjson.Hash(c); string(h[:]) != string(inv.BundleHash) {
		return nil, fmt.Errorf("stored bundle no longer matches its recorded hash")
	}
	return c, nil
}
