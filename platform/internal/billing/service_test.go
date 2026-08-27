package billing

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// fakeStore is enough storage to exercise the rules without a database.
type fakeStore struct {
	users          map[int64]*model.User
	backtestsEver  int
	backtestsMonth int
	agents         int
}

func (f *fakeStore) GetUser(_ context.Context, id int64) (*model.User, error) {
	if u, ok := f.users[id]; ok {
		return u, nil
	}
	return nil, store.ErrNotFound
}

func (f *fakeStore) UserByStripeCustomer(_ context.Context, c string) (*model.User, error) {
	for _, u := range f.users {
		if u.StripeCustomerID == c && c != "" {
			return u, nil
		}
	}
	return nil, store.ErrNotFound
}

func (f *fakeStore) SetUserBilling(_ context.Context, id int64, tier, customer, status string, ends time.Time) error {
	u, ok := f.users[id]
	if !ok {
		return store.ErrNotFound
	}
	u.Tier, u.StripeCustomerID, u.SubscriptionStatus, u.SubscriptionEnds = tier, customer, status, ends
	return nil
}

func (f *fakeStore) CountBacktests(_ context.Context, _ int64, since time.Time) (int, error) {
	if since.IsZero() {
		return f.backtestsEver, nil
	}
	return f.backtestsMonth, nil
}

func (f *fakeStore) CountAgentsForUser(context.Context, int64) (int, error) {
	return f.agents, nil
}

func newService(t *testing.T, configured bool) (*Service, *fakeStore) {
	t.Helper()
	fs := &fakeStore{users: map[int64]*model.User{
		1: {ID: 1, Email: "a@b.c", Tier: string(Free)},
	}}
	s := &Stripe{BaseURL: "https://arena.test"}
	if configured {
		s.SecretKey = "sk_test"
		s.WebhookSecret = secret
		s.PriceIDs = map[Tier]string{Pro: "price_pro", Unlimited: "price_unl"}
	}
	return &Service{
		Store:  fs,
		Stripe: s,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}, fs
}

// With nothing to sell, enforcing a paywall would lock everybody out of a
// product nobody can buy. That is a decision, so it gets a test.
func TestWithoutStripeEveryGateIsOpen(t *testing.T) {
	svc, fs := newService(t, false)
	fs.backtestsEver = 10_000
	fs.agents = 500
	user := fs.users[1]

	if svc.Enabled() {
		t.Fatal("billing reported itself as enabled with no key")
	}
	if got := svc.TierFor(user); got != Unlimited {
		t.Errorf("tier = %q, want unlimited", got)
	}
	if r := svc.CheckBacktest(context.Background(), user, true); r != nil {
		t.Errorf("refused a backtest: %v", r)
	}
	if r := svc.CheckAuthoring(context.Background(), user); r != nil {
		t.Errorf("refused authoring: %v", r)
	}
	if r := svc.CheckDuel(user); r != nil {
		t.Errorf("refused a duel: %v", r)
	}
	// And a signed-out visitor is not asked to sign in for something that is
	// not being sold.
	if r := svc.CheckBacktest(context.Background(), nil, false); r != nil {
		t.Errorf("refused an anonymous backtest: %v", r)
	}
}

func TestSignedOutIsAskedToSignIn(t *testing.T) {
	svc, _ := newService(t, true)
	r := svc.CheckBacktest(context.Background(), nil, false)
	if r == nil {
		t.Fatal("an anonymous backtest was allowed")
	}
	if r.Reason == "" {
		t.Error("refused with no explanation")
	}
}

func TestFreeAccountGetsExactlyOneRun(t *testing.T) {
	svc, fs := newService(t, true)
	user := fs.users[1]

	if r := svc.CheckBacktest(context.Background(), user, false); r != nil {
		t.Fatalf("the first run was refused: %v", r)
	}
	fs.backtestsEver, fs.backtestsMonth = 1, 1
	if r := svc.CheckBacktest(context.Background(), user, false); r == nil {
		t.Fatal("a second run was allowed on the free plan")
	}
}

// Somebody who cancels on the 3rd paid for the month. Taking the tier away on
// the 3rd would be theft with extra steps.
func TestCancellingKeepsTheTierUntilThePeriodEnds(t *testing.T) {
	svc, fs := newService(t, true)
	user := fs.users[1]
	user.Tier = string(Pro)
	user.SubscriptionStatus = "canceled"
	user.SubscriptionEnds = time.Now().Add(20 * 24 * time.Hour)

	if got := svc.TierFor(user); got != Pro {
		t.Fatalf("tier = %q immediately after cancelling, want pro", got)
	}

	user.SubscriptionEnds = time.Now().Add(-time.Hour)
	if got := svc.TierFor(user); got != Free {
		t.Fatalf("tier = %q after the period ended, want free", got)
	}
}

// A card that failed once is usually a card that will retry successfully.
func TestPastDueKeepsWorking(t *testing.T) {
	svc, fs := newService(t, true)
	user := fs.users[1]
	user.Tier = string(Pro)
	user.SubscriptionStatus = "past_due"

	if got := svc.TierFor(user); got != Pro {
		t.Fatalf("tier = %q while past due, want pro", got)
	}
}

func TestApplyUpgradesFromTheSubscribedPrice(t *testing.T) {
	svc, fs := newService(t, true)
	ctx := context.Background()

	// The metadata says pro — set when they first checked out — but the price
	// says unlimited, which is what an upgrade in Stripe's portal looks like.
	e := &Event{
		Type:       "customer.subscription.updated",
		UserID:     1,
		CustomerID: "cus_1",
		Tier:       Pro,
		Status:     "active",
		PeriodEnd:  time.Now().Add(30 * 24 * time.Hour),
	}
	if err := svc.Apply(ctx, e, "price_unl"); err != nil {
		t.Fatal(err)
	}
	if got := fs.users[1].Tier; got != string(Unlimited) {
		t.Fatalf("tier = %q; the price should win over stale metadata", got)
	}
}

func TestApplyIgnoresAnUnknownPrice(t *testing.T) {
	svc, fs := newService(t, true)
	if err := svc.Apply(context.Background(), &Event{
		Type: "customer.subscription.updated", UserID: 1, CustomerID: "cus_1",
		Tier: "gold-platinum", Status: "active",
	}, "price_invented_in_the_dashboard"); err != nil {
		t.Fatal(err)
	}
	if got := fs.users[1].Tier; got != string(Free) {
		t.Fatalf("tier = %q; an unknown price must not be stored", got)
	}
}

// Stripe retries anything that is not a 2xx, backs off, and eventually disables
// the endpoint — taking the events that do matter with it.
func TestApplyToleratesEventsAboutStrangers(t *testing.T) {
	svc, _ := newService(t, true)
	err := svc.Apply(context.Background(), &Event{
		Type: "customer.subscription.updated", CustomerID: "cus_nobody_here", Status: "active",
	}, "price_pro")
	if err != nil {
		t.Fatalf("an event about an unknown customer errored: %v", err)
	}
}

func TestApplyIgnoresEventTypesWeDoNotHandle(t *testing.T) {
	svc, fs := newService(t, true)
	before := fs.users[1].Tier
	if err := svc.Apply(context.Background(), &Event{
		Type: "invoice.upcoming", UserID: 1, CustomerID: "cus_1",
	}, "price_pro"); err != nil {
		t.Fatal(err)
	}
	if fs.users[1].Tier != before {
		t.Error("an event we do not handle changed the tier")
	}
}

func TestDeletionKeepsTheCustomerForNextTime(t *testing.T) {
	svc, fs := newService(t, true)
	fs.users[1].StripeCustomerID = "cus_1"
	fs.users[1].Tier = string(Pro)

	if err := svc.Apply(context.Background(), &Event{
		Type: "customer.subscription.deleted", UserID: 1, Status: "canceled",
		Tier: Pro, PeriodEnd: time.Now().Add(48 * time.Hour),
	}, "price_pro"); err != nil {
		t.Fatal(err)
	}
	// A returning customer should resume, not become a second customer with a
	// second card on file.
	if fs.users[1].StripeCustomerID != "cus_1" {
		t.Errorf("the customer id was dropped: %q", fs.users[1].StripeCustomerID)
	}
	if got := svc.TierFor(fs.users[1]); got != Pro {
		t.Errorf("tier = %q; the paid period had not ended yet", got)
	}
}
