package api

import (
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/billing"
)

func (s *Server) registerBillingRoutes(mux *http.ServeMux) {
	// The plans endpoint is always mounted, even with billing switched off: the
	// pricing page is part of explaining the product, and a deployment that
	// takes no money still has a free tier worth describing.
	mux.HandleFunc("GET /api/billing/plans", s.billingPlans)
	if s.Billing == nil {
		return
	}
	mux.HandleFunc("POST /api/billing/checkout", s.billingCheckout)
	mux.HandleFunc("POST /api/billing/portal", s.billingPortal)
	mux.HandleFunc("POST /api/billing/webhook", s.billingWebhook)
}

// billingPlans describes every plan and, for somebody signed in, where they
// currently stand.
//
// The dashboard needs the same numbers the handlers enforce. Sending them from
// the one place that owns them is the only way a "1 backtest left" badge cannot
// drift from the rule that actually refuses the run.
func (s *Server) billingPlans(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"plans":   billing.Plans(),
		"enabled": s.Billing != nil && s.Billing.Enabled(),
		"tier":    string(billing.Free),
	}

	if s.Auth != nil && s.Billing != nil {
		if user, ok := s.Auth.UserFromRequest(r); ok {
			out["tier"] = string(s.Billing.TierFor(user))
			out["signed_in"] = true
			if usage, err := s.Billing.UsageFor(r.Context(), user); err == nil {
				out["usage"] = usage
			}
			if user.SubscriptionStatus != "" {
				out["subscription_status"] = user.SubscriptionStatus
			}
			out["can_manage"] = user.StripeCustomerID != ""
		}
	}
	if s.Billing == nil || !s.Billing.Enabled() {
		// With nothing to sell, every gate is open. Saying so plainly beats a
		// pricing page that offers plans nobody can buy.
		out["tier"] = string(billing.Unlimited)
	}
	writeJSON(w, http.StatusOK, out)
}

type checkoutRequest struct {
	Tier string `json:"tier"`
}

func (s *Server) billingCheckout(w http.ResponseWriter, r *http.Request) {
	user, ok := s.Auth.UserFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	var req checkoutRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	tier := billing.Tier(req.Tier)
	if !billing.Valid(tier) || tier == billing.Free {
		writeError(w, http.StatusBadRequest, "pick a paid plan")
		return
	}

	url, err := s.Billing.Stripe.Checkout(r.Context(), user.ID, user.Email, user.StripeCustomerID, tier)
	if err != nil {
		if errors.Is(err, billing.ErrBillingDisabled) {
			writeError(w, http.StatusServiceUnavailable, "billing is not set up on this deployment")
			return
		}
		s.Log.Error("creating a checkout session", "err", err, "user", user.ID)
		writeError(w, http.StatusBadGateway, "could not reach the payment provider")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url})
}

func (s *Server) billingPortal(w http.ResponseWriter, r *http.Request) {
	user, ok := s.Auth.UserFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return
	}
	url, err := s.Billing.Stripe.Portal(r.Context(), user.StripeCustomerID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "there is nothing to manage on this account yet")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"url": url})
}

// billingWebhook is how a tier actually changes.
//
// Nothing a browser sends can move somebody between tiers; only this can, and
// only with a valid signature. That is the whole security model of the paywall:
// a tier the client can name is a tier the client can grant itself.
func (s *Server) billingWebhook(w http.ResponseWriter, r *http.Request) {
	// The signature covers the exact bytes, so this must be read raw rather
	// than decoded and re-encoded.
	payload, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the payload")
		return
	}

	event, err := s.Billing.Stripe.VerifyWebhook(payload, r.Header.Get("Stripe-Signature"), time.Now())
	if err != nil {
		s.Log.Warn("rejected a billing webhook", "err", err)
		writeError(w, http.StatusBadRequest, "signature")
		return
	}

	if err := s.Billing.Apply(r.Context(), event, billing.PriceFromEvent(payload)); err != nil {
		s.Log.Error("applying a billing event", "err", err, "type", event.Type)
		// A 500 asks Stripe to retry, which is what we want for a database
		// failure: the event is real and we want it eventually.
		writeError(w, http.StatusInternalServerError, "could not record that")
		return
	}
	s.Log.Info("billing event", "type", event.Type, "user", event.UserID, "status", event.Status)
	writeJSON(w, http.StatusOK, map[string]any{"received": true})
}

// refuse writes a paywall refusal in the shape the dashboard expects.
//
// 402 rather than 403: this is not "you may never", it is "not on this plan",
// and the difference is the whole point of sending an upgrade target with it.
func (s *Server) refuse(w http.ResponseWriter, r *billing.Refusal) {
	writeJSON(w, http.StatusPaymentRequired, map[string]any{
		"error":   r.Reason,
		"upgrade": string(r.Upgrade),
	})
}
