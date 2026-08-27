package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const secret = "whsec_test_secret"

func signed(t *testing.T, payload string, at time.Time) string {
	t.Helper()
	ts := fmt.Sprintf("%d", at.Unix())
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts + "." + payload))
	return fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

func testStripe() *Stripe {
	return &Stripe{
		SecretKey:     "sk_test_x",
		WebhookSecret: secret,
		PriceIDs:      map[Tier]string{Pro: "price_pro", Unlimited: "price_unl"},
		BaseURL:       "https://arena.test",
	}
}

const subscriptionPayload = `{
  "type": "customer.subscription.updated",
  "data": {"object": {
    "customer": "cus_123",
    "status": "active",
    "current_period_end": 1800000000,
    "metadata": {"user_id": "42", "tier": "pro"},
    "items": {"data": [{"price": {"id": "price_unl"}}]}
  }}
}`

func TestWebhookAcceptsAGenuineEvent(t *testing.T) {
	s := testStripe()
	now := time.Now()

	e, err := s.VerifyWebhook([]byte(subscriptionPayload), signed(t, subscriptionPayload, now), now)
	if err != nil {
		t.Fatal(err)
	}
	if e.Type != "customer.subscription.updated" {
		t.Errorf("type = %q", e.Type)
	}
	if e.UserID != 42 || e.CustomerID != "cus_123" || e.Status != "active" {
		t.Errorf("event = %+v", e)
	}
	if e.PeriodEnd.Unix() != 1800000000 {
		t.Errorf("period end = %v", e.PeriodEnd)
	}
}

// This is the test that matters. Without it, anybody who can reach the webhook
// endpoint can post themselves onto the Unlimited plan.
func TestWebhookRefusesAnythingUnsigned(t *testing.T) {
	s := testStripe()
	now := time.Now()
	good := signed(t, subscriptionPayload, now)

	cases := map[string]struct {
		payload string
		header  string
	}{
		"no header":          {subscriptionPayload, ""},
		"nonsense header":    {subscriptionPayload, "hello"},
		"no signature":       {subscriptionPayload, "t=123"},
		"no timestamp":       {subscriptionPayload, "v1=" + strings.Repeat("a", 64)},
		"wrong signature":    {subscriptionPayload, fmt.Sprintf("t=%d,v1=%s", now.Unix(), strings.Repeat("a", 64))},
		"body was changed":   {strings.Replace(subscriptionPayload, "price_unl", "price_pro", 1), good},
		"signed for another": {subscriptionPayload, signedWith(t, subscriptionPayload, now, "whsec_someone_else")},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := s.VerifyWebhook([]byte(tc.payload), tc.header, now); err != ErrBadSignature {
				t.Fatalf("err = %v, want ErrBadSignature", err)
			}
		})
	}
}

func signedWith(t *testing.T, payload string, at time.Time, key string) string {
	t.Helper()
	ts := fmt.Sprintf("%d", at.Unix())
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(ts + "." + payload))
	return fmt.Sprintf("t=%s,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))
}

// A signature is valid forever without a freshness window, so a payload
// captured today would still upgrade somebody tomorrow.
func TestWebhookRefusesAReplay(t *testing.T) {
	s := testStripe()
	now := time.Now()
	old := now.Add(-30 * time.Minute)

	if _, err := s.VerifyWebhook([]byte(subscriptionPayload), signed(t, subscriptionPayload, old), now); err != ErrBadSignature {
		t.Fatalf("a 30-minute-old event was accepted: %v", err)
	}
	// And one dated far in the future, which is the same attack from the other
	// direction.
	future := now.Add(30 * time.Minute)
	if _, err := s.VerifyWebhook([]byte(subscriptionPayload), signed(t, subscriptionPayload, future), now); err != ErrBadSignature {
		t.Fatalf("an event from the future was accepted: %v", err)
	}
}

// Stripe sends every signature valid for the endpoint while a secret is being
// rotated, so a header with one wrong and one right must pass.
func TestWebhookAcceptsOneOfSeveralSignatures(t *testing.T) {
	s := testStripe()
	now := time.Now()
	real := signed(t, subscriptionPayload, now)
	_, v1, _ := strings.Cut(real, "v1=")
	header := fmt.Sprintf("t=%d,v1=%s,v1=%s", now.Unix(), strings.Repeat("b", 64), v1)

	if _, err := s.VerifyWebhook([]byte(subscriptionPayload), header, now); err != nil {
		t.Fatalf("a rotating secret's second signature was rejected: %v", err)
	}
}

func TestWebhookWithNoSecretRefusesEverything(t *testing.T) {
	s := testStripe()
	s.WebhookSecret = ""
	now := time.Now()
	if _, err := s.VerifyWebhook([]byte(subscriptionPayload), signed(t, subscriptionPayload, now), now); err != ErrBillingDisabled {
		t.Fatalf("err = %v, want ErrBillingDisabled", err)
	}
}

func TestPriceIsReadFromTheEventNotTheMetadata(t *testing.T) {
	s := testStripe()
	// The payload says tier=pro in metadata but is billed at the unlimited
	// price — which is what an upgrade inside Stripe's own portal looks like.
	if got := PriceFromEvent([]byte(subscriptionPayload)); got != "price_unl" {
		t.Fatalf("price = %q", got)
	}
	tier, ok := s.TierForPrice("price_unl")
	if !ok || tier != Unlimited {
		t.Fatalf("TierForPrice = %q, %v", tier, ok)
	}
	if _, ok := s.TierForPrice("price_nobody_configured"); ok {
		t.Error("an unconfigured price resolved to a tier")
	}
}

func TestCustomerIsReadWhetherExpandedOrNot(t *testing.T) {
	s := testStripe()
	now := time.Now()
	expanded := `{"type":"customer.subscription.updated","data":{"object":{
		"customer": {"id": "cus_expanded", "email": "x@y.z"}, "status": "active"}}}`

	e, err := s.VerifyWebhook([]byte(expanded), signed(t, expanded, now), now)
	if err != nil {
		t.Fatal(err)
	}
	if e.CustomerID != "cus_expanded" {
		t.Fatalf("customer = %q", e.CustomerID)
	}
}

// --- checkout ---------------------------------------------------------------

func TestCheckoutCarriesTheAccountBothWays(t *testing.T) {
	var posted url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		posted = r.PostForm
		if got := r.Header.Get("Authorization"); got != "Bearer sk_test_x" {
			t.Errorf("Authorization = %q", got)
		}
		_, _ = w.Write([]byte(`{"url":"https://checkout.stripe.com/abc"}`))
	}))
	defer srv.Close()

	s := testStripe()
	s.APIBase, s.HTTP = srv.URL, srv.Client()

	url, err := s.Checkout(context.Background(), 42, "a@b.c", "", Pro)
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://checkout.stripe.com/abc" {
		t.Fatalf("url = %q", url)
	}
	if posted.Get("line_items[0][price]") != "price_pro" {
		t.Errorf("charged the wrong price: %q", posted.Get("line_items[0][price]"))
	}
	// The webhook that arrives later has no cookie, so both of these are the
	// only thread back to the account.
	if posted.Get("client_reference_id") != "42" {
		t.Errorf("client_reference_id = %q", posted.Get("client_reference_id"))
	}
	if posted.Get("subscription_data[metadata][user_id]") != "42" {
		t.Errorf("subscription metadata = %q", posted.Get("subscription_data[metadata][user_id]"))
	}
	if posted.Get("mode") != "subscription" {
		t.Errorf("mode = %q", posted.Get("mode"))
	}
}

func TestCheckoutReusesAKnownCustomer(t *testing.T) {
	var posted url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		posted = r.PostForm
		_, _ = w.Write([]byte(`{"url":"https://checkout.stripe.com/x"}`))
	}))
	defer srv.Close()

	s := testStripe()
	s.APIBase, s.HTTP = srv.URL, srv.Client()
	if _, err := s.Checkout(context.Background(), 7, "a@b.c", "cus_known", Unlimited); err != nil {
		t.Fatal(err)
	}
	if posted.Get("customer") != "cus_known" {
		t.Errorf("did not reuse the customer: %q", posted.Get("customer"))
	}
	if posted.Get("customer_email") != "" {
		t.Error("sent an email alongside a known customer, which Stripe refuses")
	}
}

func TestCheckoutRefusesAPlanWithNoPrice(t *testing.T) {
	s := testStripe()
	s.PriceIDs = map[Tier]string{Pro: "price_pro"}
	if _, err := s.Checkout(context.Background(), 1, "a@b.c", "", Unlimited); err == nil {
		t.Fatal("checked out a plan with no configured price")
	}
}

func TestUnconfiguredStripeRefuses(t *testing.T) {
	s := &Stripe{}
	if s.Configured() {
		t.Fatal("an empty client reported itself as configured")
	}
	if _, err := s.Checkout(context.Background(), 1, "a@b.c", "", Pro); err != ErrBillingDisabled {
		t.Errorf("Checkout: %v", err)
	}
	if _, err := s.Portal(context.Background(), "cus_1"); err != ErrBillingDisabled {
		t.Errorf("Portal: %v", err)
	}
}

func TestStripeErrorsCarryTheirMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"No such price: price_pro"}}`))
	}))
	defer srv.Close()

	s := testStripe()
	s.APIBase, s.HTTP = srv.URL, srv.Client()
	_, err := s.Checkout(context.Background(), 1, "a@b.c", "", Pro)
	if err == nil || !strings.Contains(err.Error(), "No such price") {
		t.Fatalf("err = %v; the message from stripe was lost", err)
	}
}

// Which shape a webhook arrives in depends on the API version pinned to the
// endpoint in Stripe's dashboard, not on the version this code sends when it
// calls out. Reading only one of them sets PeriodEnd to zero, and a cancelled
// subscription with no period end drops to free immediately — taking away the
// month somebody paid for.
func TestPeriodEndIsReadFromEitherShape(t *testing.T) {
	s := testStripe()
	now := time.Now()

	onTheSubscription := `{"type":"customer.subscription.updated","data":{"object":{
		"customer":"cus_1","status":"active","current_period_end":1800000000,
		"items":{"data":[{"price":{"id":"price_pro"}}]}}}}`

	onTheItem := `{"type":"customer.subscription.updated","data":{"object":{
		"customer":"cus_1","status":"active",
		"items":{"data":[{"price":{"id":"price_pro"},"current_period_end":1800000000}]}}}}`

	for name, payload := range map[string]string{
		"on the subscription": onTheSubscription,
		"on the item":         onTheItem,
	} {
		t.Run(name, func(t *testing.T) {
			e, err := s.VerifyWebhook([]byte(payload), signed(t, payload, now), now)
			if err != nil {
				t.Fatal(err)
			}
			if e.PeriodEnd.Unix() != 1800000000 {
				t.Fatalf("PeriodEnd = %v (unix %d), want 1800000000", e.PeriodEnd, e.PeriodEnd.Unix())
			}
		})
	}
}

// And the consequence, end to end: a cancellation whose period end went
// missing must not silently downgrade somebody on the spot.
func TestACancellationWithNoPeriodEndDoesNotStealTheMonth(t *testing.T) {
	s := testStripe()
	now := time.Now()
	future := now.Add(20 * 24 * time.Hour).Unix()
	payload := fmt.Sprintf(`{"type":"customer.subscription.deleted","data":{"object":{
		"customer":"cus_1","status":"canceled",
		"items":{"data":[{"price":{"id":"price_pro"},"current_period_end":%d}]}}}}`, future)

	e, err := s.VerifyWebhook([]byte(payload), signed(t, payload, now), now)
	if err != nil {
		t.Fatal(err)
	}
	if e.PeriodEnd.IsZero() {
		t.Fatal("PeriodEnd was lost, so this cancellation would downgrade immediately")
	}
	if !e.PeriodEnd.After(now) {
		t.Fatalf("PeriodEnd = %v, which is not in the future", e.PeriodEnd)
	}
}
