package decision

import "math"

// Price is the `price` key of a vendor config, the key the cost manager
// reads, in USD per token. InputCacheWriteUSDPerToken is decide's addition
// for providers that bill a cache write above the input price.
type Price struct {
	InputUSDPerToken           float64 `json:"input_usd_per_token"`
	InputCachedUSDPerToken     float64 `json:"input_cached_usd_per_token"`
	InputCacheWriteUSDPerToken float64 `json:"input_cache_write_usd_per_token,omitempty"`
	OutputUSDPerToken          float64 `json:"output_usd_per_token"`
}

// CostUSD is usage times the price. It is nil when the price is absent or
// all zero (unpriced, never a false 0) or when usage is unknown. A cached
// or cache-write token without its own price costs the input price.
func (p *Price) CostUSD(u *Usage) *float64 {
	if p == nil || u == nil || !p.priced() {
		return nil
	}
	cached := p.InputCachedUSDPerToken
	if cached == 0 {
		cached = p.InputUSDPerToken
	}
	write := p.InputCacheWriteUSDPerToken
	if write == 0 {
		write = p.InputUSDPerToken
	}
	uncached := max(u.InputTokens-u.CachedInputTokens-u.CacheWriteTokens, 0)
	cost := float64(uncached)*p.InputUSDPerToken +
		float64(u.CachedInputTokens)*cached +
		float64(u.CacheWriteTokens)*write +
		float64(u.OutputTokens)*p.OutputUSDPerToken
	// Float noise below a picodollar is not a fact about the bill.
	cost = math.Round(cost*1e12) / 1e12
	return &cost
}

func (p *Price) priced() bool {
	return p.InputUSDPerToken > 0 || p.InputCachedUSDPerToken > 0 || p.InputCacheWriteUSDPerToken > 0 || p.OutputUSDPerToken > 0
}
