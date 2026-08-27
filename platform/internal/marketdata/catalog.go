// Package marketdata adapts external price sources into the platform's single
// normalized Tick, and resolves historical bars into local CSV files the engine
// can replay.
//
// Everything asset-class-specific lives here. Downstream — the arena, the risk
// gate, the engine — sees only instruments and ticks, which is what lets a new
// asset class be added without touching them.
package marketdata

import (
	"strings"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Catalog is the set of instruments the platform knows how to price.
//
// Kept as a small explicit table rather than discovered from an exchange
// listing: the arena trades a handful of liquid instruments, and an explicit
// table is one place to look when something is quoted wrongly.
type Catalog struct {
	instruments map[string]model.Instrument
	order       []string
}

func NewCatalog() *Catalog {
	c := &Catalog{instruments: map[string]model.Instrument{}}
	for _, i := range defaultInstruments() {
		c.Add(i)
	}
	return c
}

func (c *Catalog) Add(i model.Instrument) {
	if _, exists := c.instruments[i.Symbol]; !exists {
		c.order = append(c.order, i.Symbol)
	}
	c.instruments[i.Symbol] = i
}

func (c *Catalog) Get(symbol string) (model.Instrument, bool) {
	i, ok := c.instruments[symbol]
	return i, ok
}

func (c *Catalog) List() []model.Instrument {
	out := make([]model.Instrument, 0, len(c.order))
	for _, s := range c.order {
		out = append(out, c.instruments[s])
	}
	return out
}

func (c *Catalog) SymbolsOfClass(class model.AssetClass) []string {
	var out []string
	for _, s := range c.order {
		if c.instruments[s].Class == class {
			out = append(out, s)
		}
	}
	return out
}

func defaultInstruments() []model.Instrument {
	return []model.Instrument{
		{
			Symbol: "BTC-USD", Class: model.ClassCrypto, Settlement: model.SettlementContinuous,
			Venue: "COINBASE", TickSize: 0.01, LotSize: 0.00000001, QuoteCcy: "USD",
			Shortable: true, Source: "coinbase",
		},
		{
			Symbol: "ETH-USD", Class: model.ClassCrypto, Settlement: model.SettlementContinuous,
			Venue: "COINBASE", TickSize: 0.01, LotSize: 0.00000001, QuoteCcy: "USD",
			Shortable: true, Source: "coinbase",
		},
		{
			Symbol: "SOL-USD", Class: model.ClassCrypto, Settlement: model.SettlementContinuous,
			Venue: "COINBASE", TickSize: 0.01, LotSize: 0.00000001, QuoteCcy: "USD",
			Shortable: true, Source: "coinbase",
		},
		{
			Symbol: "AAPL", Class: model.ClassEquity, Settlement: model.SettlementContinuous,
			Venue: "XNAS", TickSize: 0.01, LotSize: 1, QuoteCcy: "USD",
			CalendarID: "XNYS", Shortable: true, Source: "equities",
		},
		{
			Symbol: "SPY", Class: model.ClassEquity, Settlement: model.SettlementContinuous,
			Venue: "ARCX", TickSize: 0.01, LotSize: 1, QuoteCcy: "USD",
			CalendarID: "XNYS", Shortable: true, Source: "equities",
		},
		{
			Symbol: "NVDA", Class: model.ClassEquity, Settlement: model.SettlementContinuous,
			Venue: "XNAS", TickSize: 0.01, LotSize: 1, QuoteCcy: "USD",
			CalendarID: "XNYS", Shortable: true, Source: "equities",
		},
	}
}

// SyntheticPrefix marks a symbol as generated rather than real.
//
// Explicit rather than a silent fallback. A backtest that quietly ran on made-up
// data because a download failed is worse than one that failed outright: the
// numbers look real and the conclusion is worthless.
const SyntheticPrefix = "SYN-"

func IsSynthetic(symbol string) bool {
	return strings.HasPrefix(symbol, SyntheticPrefix)
}

// SyntheticInstrument builds an instrument for a generated series.
func SyntheticInstrument(symbol string) model.Instrument {
	return model.Instrument{
		Symbol: symbol, Class: model.ClassCrypto, Settlement: model.SettlementContinuous,
		Venue: "SYNTHETIC", TickSize: 0.01, LotSize: 0.00000001, QuoteCcy: "USD",
		Shortable: true, Source: "synthetic",
	}
}

// ClassOf resolves a symbol's asset class for the engine's job description.
//
// A symbol the catalog has never seen is classified from its shape rather than
// refused. The catalog holds whatever the live arena is running — four
// instruments — while search reaches every Coinbase pair and every listed
// stock. Refusing anything outside the catalog meant a user could find QCOM,
// chart it, press run, and be told it does not exist.
func (c *Catalog) ClassOf(symbol string) (string, error) {
	if IsSynthetic(symbol) {
		return string(model.ClassCrypto), nil
	}
	if i, ok := c.Get(symbol); ok {
		return string(i.Class), nil
	}
	return string(InferClass(symbol)), nil
}

// InferClass guesses what kind of instrument a symbol names.
//
// A Coinbase pair is BASE-QUOTE against a known fiat or stablecoin; a Kalshi
// ticker starts with KX; anything else is treated as a stock, which is the
// cheapest case to be wrong about — the data source simply reports no such
// symbol, which is a better error than "unknown symbol" from our own catalog.
func InferClass(symbol string) model.AssetClass {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	if strings.HasPrefix(upper, "KX") {
		return model.ClassEvent
	}
	if i := strings.LastIndex(upper, "-"); i > 0 {
		switch upper[i+1:] {
		case "USD", "USDC", "USDT", "EUR", "GBP", "BTC", "ETH", "DAI":
			return model.ClassCrypto
		}
	}
	return model.ClassEquity
}
