package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stripe talks to Stripe over its REST API.
//
// Deliberately not the official SDK. Four calls are needed — create a checkout
// session, create a portal session, read a subscription, verify a webhook — and
// the SDK is a large dependency with its own release cadence for the privilege
// of not writing them. The rest of this platform reaches providers the same
// way, so this is the house style rather than an exception.
type Stripe struct {
	SecretKey string
	// The signing secret for the webhook endpoint, from the Stripe dashboard.
	// Without it webhooks are refused outright rather than trusted.
	WebhookSecret string
	// Price IDs, one per paid tier.
	PriceIDs map[Tier]string
	// Where Stripe returns people after checkout or the billing portal.
	BaseURL string

	HTTP *http.Client
	// The API root, as a field so tests can stand a server in front of it.
	APIBase string
}

// Configured reports whether payments can be taken here.
//
// A deployment without a key is the normal local state and a coherent way to
// run this publicly: with billing off, every gate is open. That is a decision
// about pricing, not a broken install, so nothing logs an error about it.
func (s *Stripe) Configured() bool {
	return s != nil && s.SecretKey != "" && len(s.PriceIDs) > 0
}

func (s *Stripe) apiBase() string {
	if s.APIBase != "" {
		return s.APIBase
	}
	return "https://api.stripe.com"
}

func (s *Stripe) client() *http.Client {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (s *Stripe) post(ctx context.Context, path string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.apiBase()+path,
		strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.SecretKey)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Stripe pins behaviour to a version per account, but stating it here means
	// an account-level upgrade cannot silently change the shape of what we
	// parse below.
	req.Header.Set("Stripe-Version", "2024-06-20")

	resp, err := s.client().Do(req)
	if err != nil {
		return fmt.Errorf("reaching stripe: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		if e.Error.Message != "" {
			return fmt.Errorf("stripe: %s", e.Error.Message)
		}
		return fmt.Errorf("stripe returned %d", resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}

// Checkout starts a subscription and returns the URL to send somebody to.
//
// `userID` is carried in client_reference_id and in the subscription's
// metadata. The webhook that arrives later has no session cookie, so this is
// the only thread back to the account — and putting it in both places means a
// subscription updated months afterwards is still attributable.
func (s *Stripe) Checkout(ctx context.Context, userID int64, email string, customerID string, tier Tier) (string, error) {
	if !s.Configured() {
		return "", ErrBillingDisabled
	}
	price, ok := s.PriceIDs[tier]
	if !ok || price == "" {
		return "", fmt.Errorf("no price is configured for the %s plan", tier)
	}

	form := url.Values{
		"mode":                                 {"subscription"},
		"line_items[0][price]":                 {price},
		"line_items[0][quantity]":              {"1"},
		"client_reference_id":                  {strconv.FormatInt(userID, 10)},
		"subscription_data[metadata][user_id]": {strconv.FormatInt(userID, 10)},
		"subscription_data[metadata][tier]":    {string(tier)},
		"success_url":                          {s.BaseURL + "/?billing=ok"},
		"cancel_url":                           {s.BaseURL + "/?billing=cancelled"},
		// Somebody who cancelled and came back should land on the card they
		// already have rather than typing it again.
		"allow_promotion_codes": {"true"},
	}
	if customerID != "" {
		form.Set("customer", customerID)
	} else if email != "" {
		form.Set("customer_email", email)
	}

	var out struct {
		URL string `json:"url"`
	}
	if err := s.post(ctx, "/v1/checkout/sessions", form, &out); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", errors.New("stripe did not return a checkout url")
	}
	return out.URL, nil
}

// Portal returns a URL where somebody can change or cancel their own plan.
//
// Cancelling is Stripe's own screen rather than one here on purpose: a
// cancellation flow written by the company being cancelled is where dark
// patterns come from, and there is nothing to gain by making it hard.
func (s *Stripe) Portal(ctx context.Context, customerID string) (string, error) {
	if !s.Configured() {
		return "", ErrBillingDisabled
	}
	if customerID == "" {
		return "", errors.New("this account has never been billed")
	}
	form := url.Values{
		"customer":   {customerID},
		"return_url": {s.BaseURL + "/"},
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := s.post(ctx, "/v1/billing_portal/sessions", form, &out); err != nil {
		return "", err
	}
	return out.URL, nil
}

var ErrBillingDisabled = errors.New("billing is not configured on this deployment")

// --- webhooks ---------------------------------------------------------------

// ErrBadSignature means the payload did not come from Stripe.
var ErrBadSignature = errors.New("the webhook signature did not verify")

// Event is the part of a Stripe event this platform acts on.
type Event struct {
	Type   string
	UserID int64
	// Stripe's customer id, which is how a later event finds the account.
	CustomerID string
	Tier       Tier
	Status     string
	// When the paid period ends. A cancelled subscription keeps its tier until
	// then, because the month was paid for.
	PeriodEnd time.Time
}

// VerifyWebhook checks the signature and extracts what we act on.
//
// The signature covers `timestamp + "." + raw body`, which is the same scheme
// this platform uses for its own agent webhooks — for the same reason: without
// the separator, a timestamp and body can be re-split to forge a second valid
// message, and without the timestamp a captured request replays forever.
func (s *Stripe) VerifyWebhook(payload []byte, header string, now time.Time) (*Event, error) {
	if s.WebhookSecret == "" {
		return nil, ErrBillingDisabled
	}
	timestamp, signatures := parseStripeSignature(header)
	if timestamp == "" || len(signatures) == 0 {
		return nil, ErrBadSignature
	}

	ts, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return nil, ErrBadSignature
	}
	// Five minutes, Stripe's own recommendation. A signature is valid forever
	// without a window, so a payload captured today replays tomorrow.
	if age := now.Sub(time.Unix(ts, 0)); age > 5*time.Minute || age < -5*time.Minute {
		return nil, ErrBadSignature
	}

	mac := hmac.New(sha256.New, []byte(s.WebhookSecret))
	mac.Write([]byte(timestamp))
	mac.Write([]byte("."))
	mac.Write(payload)
	want := hex.EncodeToString(mac.Sum(nil))

	// Stripe sends every signature valid for the endpoint, so a secret being
	// rotated has two. Any one matching is enough.
	matched := false
	for _, got := range signatures {
		if hmac.Equal([]byte(want), []byte(got)) {
			matched = true
		}
	}
	if !matched {
		return nil, ErrBadSignature
	}
	return parseEvent(payload)
}

func parseStripeSignature(header string) (timestamp string, signatures []string) {
	for _, part := range strings.Split(header, ",") {
		key, value, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		switch key {
		case "t":
			timestamp = value
		case "v1":
			signatures = append(signatures, value)
		}
	}
	return timestamp, signatures
}

// parseEvent reads the fields we act on out of a verified payload.
//
// Unknown event types are not an error. Stripe sends whatever the endpoint is
// subscribed to plus whatever it adds later, and an endpoint that 500s on an
// event it does not care about gets retried, backed off, and eventually
// disabled — taking the events that do matter with it.
func parseEvent(payload []byte) (*Event, error) {
	var envelope struct {
		Type string `json:"type"`
		Data struct {
			Object struct {
				// checkout.session
				ClientReferenceID string `json:"client_reference_id"`
				Customer          any    `json:"customer"`
				Subscription      any    `json:"subscription"`
				// customer.subscription.*
				Status            string `json:"status"`
				CurrentPeriodEnd  int64  `json:"current_period_end"`
				CancelAtPeriodEnd bool   `json:"cancel_at_period_end"`
				Metadata          struct {
					UserID string `json:"user_id"`
					Tier   string `json:"tier"`
				} `json:"metadata"`
				Items struct {
					Data []struct {
						Price struct {
							ID string `json:"id"`
						} `json:"price"`
						// Newer Stripe API versions moved the billing period
						// onto the item. Which shape arrives depends on the
						// version pinned to the *webhook endpoint*, not on the
						// version this code sends when it calls out, so both
						// have to be read.
						CurrentPeriodEnd int64 `json:"current_period_end"`
					} `json:"data"`
				} `json:"items"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return nil, fmt.Errorf("unreadable webhook payload: %w", err)
	}

	obj := envelope.Data.Object
	e := &Event{
		Type:       envelope.Type,
		CustomerID: stripeID(obj.Customer),
		Status:     obj.Status,
		Tier:       Tier(obj.Metadata.Tier),
	}
	// Getting this wrong is not cosmetic: a cancelled subscription with no
	// period end drops to free immediately, taking away the month somebody
	// paid for.
	if end := obj.CurrentPeriodEnd; end > 0 {
		e.PeriodEnd = time.Unix(end, 0)
	} else if items := obj.Items.Data; len(items) > 0 && items[0].CurrentPeriodEnd > 0 {
		e.PeriodEnd = time.Unix(items[0].CurrentPeriodEnd, 0)
	}
	if id := obj.Metadata.UserID; id != "" {
		e.UserID, _ = strconv.ParseInt(id, 10, 64)
	}
	if e.UserID == 0 && obj.ClientReferenceID != "" {
		e.UserID, _ = strconv.ParseInt(obj.ClientReferenceID, 10, 64)
	}
	return e, nil
}

// stripeID reads an id that Stripe sends either as a string or, when expanded,
// as the whole object.
func stripeID(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		if id, ok := t["id"].(string); ok {
			return id
		}
	}
	return ""
}

// TierForPrice maps a Stripe price back to a tier.
//
// The subscription events carry a price, not a tier: somebody who upgrades in
// the billing portal never passes through our checkout, so the metadata we set
// there is stale. The price is what Stripe is actually charging.
func (s *Stripe) TierForPrice(priceID string) (Tier, bool) {
	for tier, id := range s.PriceIDs {
		if id != "" && id == priceID {
			return tier, true
		}
	}
	return "", false
}

// PriceFromEvent reads the subscribed price out of a subscription payload.
func PriceFromEvent(payload []byte) string {
	var envelope struct {
		Data struct {
			Object struct {
				Items struct {
					Data []struct {
						Price struct {
							ID string `json:"id"`
						} `json:"price"`
					} `json:"data"`
				} `json:"items"`
			} `json:"object"`
		} `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return ""
	}
	if items := envelope.Data.Object.Items.Data; len(items) > 0 {
		return items[0].Price.ID
	}
	return ""
}
