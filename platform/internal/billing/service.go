package billing

import (
	"context"
	"log/slog"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

// Store is the slice of storage billing needs.
type Store interface {
	GetUser(ctx context.Context, id int64) (*model.User, error)
	UserByStripeCustomer(ctx context.Context, customerID string) (*model.User, error)
	SetUserBilling(ctx context.Context, userID int64, tier, customerID, status string, endsAt time.Time) error
	CountBacktests(ctx context.Context, userID int64, since time.Time) (int, error)
	CountAgentsForUser(ctx context.Context, userID int64) (int, error)
}

// Service answers "is this allowed" and keeps tiers in step with Stripe.
type Service struct {
	Store  Store
	Stripe *Stripe
	Log    *slog.Logger
}

// Enabled reports whether tiers are enforced at all.
//
// With no Stripe key there is no way to upgrade, so enforcing a paywall would
// lock everybody out of a product nobody can buy. Billing off means every gate
// is open — a deliberate, stated position rather than an oversight.
func (s *Service) Enabled() bool {
	return s != nil && s.Stripe.Configured()
}

// TierFor reports the effective tier of an account.
//
// "Effective" because a subscription that has been cancelled keeps its tier
// until the period it was paid for runs out. Somebody who cancels on the 3rd
// bought the month, and taking it away on the 3rd would be theft with extra
// steps.
func (s *Service) TierFor(u *model.User) Tier {
	if u == nil {
		return Free
	}
	if !s.Enabled() {
		// Nothing to sell means nothing to withhold.
		return Unlimited
	}
	t := Tier(u.Tier)
	if !Valid(t) || t == Free {
		return Free
	}
	// past_due keeps working: a card that failed once is usually a card that
	// will retry successfully, and locking somebody out mid-backtest over a
	// bank's fraud heuristic is a bad trade for both sides.
	switch u.SubscriptionStatus {
	case "canceled", "unpaid", "incomplete_expired":
		if u.SubscriptionEnds.IsZero() || time.Now().After(u.SubscriptionEnds) {
			return Free
		}
	}
	return t
}

// UsageFor counts what an account has done.
func (s *Service) UsageFor(ctx context.Context, u *model.User) (Usage, error) {
	if u == nil {
		return Usage{}, nil
	}
	var usage Usage
	var err error
	if usage.BacktestsEver, err = s.Store.CountBacktests(ctx, u.ID, time.Time{}); err != nil {
		return usage, err
	}
	if usage.BacktestsThisMonth, err = s.Store.CountBacktests(ctx, u.ID, MonthStart(time.Now())); err != nil {
		return usage, err
	}
	if usage.Agents, err = s.Store.CountAgentsForUser(ctx, u.ID); err != nil {
		return usage, err
	}
	return usage, nil
}

// CheckBacktest is the gate in front of starting a run.
//
// A nil return means go ahead. Errors from counting are treated as "allow":
// a database hiccup should cost us one free backtest, not lock out somebody who
// has paid.
func (s *Service) CheckBacktest(ctx context.Context, u *model.User, custom bool) *Refusal {
	if !s.Enabled() {
		return nil
	}
	if u == nil {
		return &Refusal{
			Reason:  "Sign in to run a backtest. It is free, and takes one email.",
			Upgrade: Free,
		}
	}
	usage, err := s.UsageFor(ctx, u)
	if err != nil {
		s.Log.Error("counting usage", "err", err, "user", u.ID)
		return nil
	}
	return AllowBacktest(s.TierFor(u), usage, custom)
}

// CheckAuthoring is the gate in front of the agent builder.
func (s *Service) CheckAuthoring(ctx context.Context, u *model.User) *Refusal {
	if !s.Enabled() {
		return nil
	}
	if u == nil {
		return &Refusal{Reason: "Sign in to build an agent.", Upgrade: Free}
	}
	usage, err := s.UsageFor(ctx, u)
	if err != nil {
		s.Log.Error("counting usage", "err", err, "user", u.ID)
		return nil
	}
	return AllowAuthoring(s.TierFor(u), usage)
}

// CheckDuel is the gate in front of the rated ladder.
func (s *Service) CheckDuel(u *model.User) *Refusal {
	if !s.Enabled() {
		return nil
	}
	if u == nil {
		return &Refusal{Reason: "Sign in to enter a duel.", Upgrade: Free}
	}
	return AllowDuel(s.TierFor(u))
}

// Apply records a verified Stripe event.
//
// The price on the subscription decides the tier, not the metadata we set at
// checkout: somebody who upgrades inside Stripe's billing portal never passes
// back through our checkout, so the metadata would be a month out of date while
// the price is what they are actually being charged.
func (s *Service) Apply(ctx context.Context, e *Event, priceID string) error {
	user, err := s.userFor(ctx, e)
	if err != nil {
		// Not every event is about somebody we know — a customer created in
		// the Stripe dashboard by hand, for one. Nothing to do, and nothing
		// wrong; returning an error here would make Stripe retry forever.
		s.Log.Info("billing event for an unknown account", "type", e.Type, "customer", e.CustomerID)
		return nil
	}

	tier := e.Tier
	if resolved, ok := s.Stripe.TierForPrice(priceID); ok {
		tier = resolved
	}

	switch e.Type {
	case "checkout.session.completed":
		// The subscription events that follow carry the real status and period;
		// this one exists to bind the Stripe customer to the account before
		// anything else refers to it.
		if e.CustomerID != "" {
			return s.Store.SetUserBilling(ctx, user.ID, string(orFree(tier)), e.CustomerID, "active", e.PeriodEnd)
		}
		return nil

	case "customer.subscription.created", "customer.subscription.updated":
		return s.Store.SetUserBilling(ctx, user.ID, string(orFree(tier)), customerOr(e, user), e.Status, e.PeriodEnd)

	case "customer.subscription.deleted":
		// Down to free, but not before the paid period ends.
		return s.Store.SetUserBilling(ctx, user.ID, string(tier), customerOr(e, user), "canceled", e.PeriodEnd)
	}
	return nil
}

func (s *Service) userFor(ctx context.Context, e *Event) (*model.User, error) {
	if e.UserID != 0 {
		if u, err := s.Store.GetUser(ctx, e.UserID); err == nil {
			return u, nil
		}
	}
	return s.Store.UserByStripeCustomer(ctx, e.CustomerID)
}

func customerOr(e *Event, u *model.User) string {
	if e.CustomerID != "" {
		return e.CustomerID
	}
	return u.StripeCustomerID
}

// orFree keeps an unrecognised tier from being written to the database.
//
// A price we do not know is a price added in the Stripe dashboard without a
// matching entry here. Storing its name would leave an account on a tier this
// build cannot reason about; free is the safe direction to be wrong in, and
// the log line says what happened.
func orFree(t Tier) Tier {
	if Valid(t) {
		return t
	}
	return Free
}
