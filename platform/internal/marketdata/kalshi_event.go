package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// EventMarket is one prediction market, described the way the venue selling it
// describes it.
//
// A stock is an instrument with a price. A prediction market is a question with
// outcomes, and the price is a probability attached to one of them. Charting it
// as if it were the former loses the question, the other outcomes, and the
// resolution rules — which is most of what somebody looking at it wants.
type EventMarket struct {
	Ticker      string `json:"ticker"`
	EventTicker string `json:"event_ticker"`
	// The event's own title: "2028 U.S. Presidential Election winner?"
	EventTitle string `json:"event_title"`
	// The question as asked on the contract.
	Question string `json:"question"`
	// Which outcome this contract is about: "J.D. Vance".
	Outcome  string `json:"outcome"`
	Category string `json:"category,omitempty"`

	// Probabilities in [0,1]. Yes and no always sum to one.
	YesBid float64 `json:"yes_bid"`
	YesAsk float64 `json:"yes_ask"`
	Last   float64 `json:"last"`

	Volume       float64 `json:"volume"`
	Volume24H    float64 `json:"volume_24h"`
	OpenInterest float64 `json:"open_interest"`

	OpensAt  int64  `json:"opens_at,omitempty"`
	ClosesAt int64  `json:"closes_at,omitempty"`
	Status   string `json:"status,omitempty"`
	// How this resolves, in the venue's own words. The one piece of text that
	// decides whether a position was right.
	Rules string `json:"rules,omitempty"`

	// The other outcomes of the same question, most likely first.
	Siblings []EventOutcome `json:"siblings,omitempty"`
}

// EventOutcome is one of the other answers to the same question.
type EventOutcome struct {
	Ticker  string  `json:"ticker"`
	Outcome string  `json:"outcome"`
	Last    float64 `json:"last"`
	YesBid  float64 `json:"yes_bid"`
	YesAsk  float64 `json:"yes_ask"`
	Volume  float64 `json:"volume"`
}

// EventDetail describes one contract and the question it belongs to.
func (k *Kalshi) EventDetail(ctx context.Context, ticker string) (*EventMarket, error) {
	if k == nil {
		return nil, fmt.Errorf("prediction markets are not configured on this deployment")
	}

	raw, err := k.Raw(ctx, "/markets/"+ticker, "")
	if err != nil {
		return nil, err
	}
	var mr struct {
		Market kalshiMarket `json:"market"`
	}
	if err := json.Unmarshal(raw, &mr); err != nil {
		return nil, fmt.Errorf("kalshi described %s in a shape we could not read: %w", ticker, err)
	}
	m := mr.Market

	out := &EventMarket{
		Ticker:       ticker,
		EventTicker:  m.EventTicker,
		Question:     m.Title,
		Outcome:      m.YesSubmit,
		YesBid:       m.yesBid(),
		YesAsk:       m.yesAsk(),
		Last:         m.lastPrice(),
		Volume:       firstNumber(m.VolumeFP),
		Volume24H:    m.volume24h(),
		OpenInterest: firstNumber(m.OpenInterestFP),
		Status:       m.Status,
		Rules:        m.RulesPrimary,
	}
	if t, err := time.Parse(time.RFC3339, m.OpenTime); err == nil {
		out.OpensAt = t.UnixNano()
	}
	if t, err := time.Parse(time.RFC3339, m.CloseTime); err == nil {
		out.ClosesAt = t.UnixNano()
	}
	if out.Outcome == "" {
		out.Outcome = strings.TrimPrefix(strings.TrimSpace(m.Subtitle), ":: ")
	}

	// The siblings are the rest of the answer. Failing to fetch them is not a
	// reason to show nothing — the contract itself is still worth looking at.
	if m.EventTicker != "" {
		if title, category, siblings, err := k.eventOutcomes(ctx, m.EventTicker, ticker); err == nil {
			out.EventTitle, out.Category, out.Siblings = title, category, siblings
		} else {
			k.Log.Info("could not load the other outcomes", "event", m.EventTicker, "err", err)
		}
	}
	if out.EventTitle == "" {
		out.EventTitle = m.Title
	}
	return out, nil
}

func (k *Kalshi) eventOutcomes(ctx context.Context, eventTicker, exclude string) (string, string, []EventOutcome, error) {
	raw, err := k.Raw(ctx, "/events/"+eventTicker, "with_nested_markets=true")
	if err != nil {
		return "", "", nil, err
	}
	var resp struct {
		Event struct {
			Title    string         `json:"title"`
			Category string         `json:"category"`
			Markets  []kalshiMarket `json:"markets"`
		} `json:"event"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", "", nil, err
	}

	outcomes := make([]EventOutcome, 0, len(resp.Event.Markets))
	for _, m := range resp.Event.Markets {
		if m.Ticker == exclude || m.IsProvisional {
			continue
		}
		label := m.YesSubmit
		if label == "" {
			label = strings.TrimPrefix(strings.TrimSpace(m.Subtitle), ":: ")
		}
		if label == "" {
			label = m.Ticker
		}
		outcomes = append(outcomes, EventOutcome{
			Ticker:  m.Ticker,
			Outcome: label,
			Last:    m.lastPrice(),
			YesBid:  m.yesBid(),
			YesAsk:  m.yesAsk(),
			Volume:  firstNumber(m.VolumeFP),
		})
	}
	// Most likely first: that is the order somebody reads a field of runners in.
	sort.SliceStable(outcomes, func(i, j int) bool { return outcomes[i].Last > outcomes[j].Last })
	return resp.Event.Title, resp.Event.Category, outcomes, nil
}

func firstNumber(s string) float64 {
	v, _ := parseDollars(s)
	return v
}
