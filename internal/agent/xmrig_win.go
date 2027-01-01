//go:build windows

package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/oasis-ops/oasis/pkg/protocol"
)

const defaultWinXmrigAPI = "http://127.0.0.1:18080/1/summary"

func resolveWinXmrigPool(pool string, tls any) string {
	pool = strings.TrimSpace(pool)
	if pool == "" || strings.Contains(pool, "://") {
		return pool
	}
	useTLS := false
	switch v := tls.(type) {
	case bool:
		useTLS = v
	case string:
		s := strings.TrimSpace(strings.ToLower(v))
		useTLS = s != "" && s != "false" && s != "0" && s != "none" && s != "off"
	}
	if useTLS {
		return "stratum+ssl://" + pool
	}
	return pool
}

// externalXmrigMetrics reads the local xmrig HTTP API (default 127.0.0.1:18080,
// overridable via OASIS_WIN_XMRIG_API) and exposes it as a synthetic miner
// instance so Windows hosts can report hashrate and pool details.
func externalXmrigMetrics(ctx context.Context) []protocol.MinerInstanceMetrics {
	apiURL := strings.TrimSpace(os.Getenv("OASIS_WIN_XMRIG_API"))
	if apiURL == "" {
		apiURL = defaultWinXmrigAPI
	}
	cl := &http.Client{Timeout: 1500 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil
	}
	resp, err := cl.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var s struct {
		Version    string `json:"version"`
		Uptime     int64  `json:"uptime"`
		Algo       string `json:"algo"`
		Connection struct {
			Pool string `json:"pool"`
			TLS  any    `json:"tls"`
		} `json:"connection"`
		Hashrate struct {
			Total []*float64 `json:"total"`
		} `json:"hashrate"`
		Results struct {
			SharesGood  int64 `json:"shares_good"`
			SharesTotal int64 `json:"shares_total"`
		} `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		return nil
	}
	var hs float64
	for _, v := range s.Hashrate.Total {
		if v != nil {
			hs = *v
			break
		}
	}
	accepted := s.Results.SharesGood
	rejected := s.Results.SharesTotal - s.Results.SharesGood
	if rejected < 0 {
		rejected = 0
	}
	up := float64(s.Uptime)
	algo := strings.TrimSpace(s.Algo)
	if algo == "" {
		algo = "rx/0"
	}
	pool := resolveWinXmrigPool(s.Connection.Pool, s.Connection.TLS)
	return []protocol.MinerInstanceMetrics{{
		Instance:       "cpu-1",
		Desired:        "running",
		Phase:          "running",
		ProcessAlive:   true,
		SheetName:      "xmrig (Windows)",
		MinerName:      "xmrig",
		PackageVersion: s.Version,
		ConfiguredCoin: "XMR",
		ConfiguredAlgo: algo,
		Pool:           pool,
		Stats: &protocol.MinerStats{
			Version:    s.Version,
			Coin:       "XMR",
			Algorithm:  algo,
			HashrateHS: &hs,
			Accepted:   &accepted,
			Rejected:   &rejected,
			UptimeSec:  &up,
		},
	}}
}
