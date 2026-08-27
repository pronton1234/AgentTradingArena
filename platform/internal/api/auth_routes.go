package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/pronton1234/agent-trading-arena/platform/internal/auth"
	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
)

func (s *Server) registerAuthRoutes(mux *http.ServeMux) {
	if s.Auth == nil {
		return
	}
	mux.HandleFunc("POST /api/auth/request", s.requestSignInLink)
	mux.HandleFunc("GET /api/auth/callback", s.signInCallback)
	mux.HandleFunc("GET /api/auth/google", s.googleStart)
	mux.HandleFunc("GET /api/auth/google/callback", s.googleCallback)
	mux.HandleFunc("GET /api/auth/methods", s.authMethods)
	mux.HandleFunc("POST /api/auth/signout", s.signOut)
	mux.HandleFunc("GET /api/me", s.currentUser)
	mux.HandleFunc("GET /api/me/agents", s.myAgents)
}

type signInRequest struct {
	Email string `json:"email"`
}

// requestSignInLink always reports success.
//
// Telling an anonymous caller whether an address was rate limited, or exists,
// turns this endpoint into an account-enumeration oracle. The real outcome goes
// to the log, not to the response.
func (s *Server) requestSignInLink(w http.ResponseWriter, r *http.Request) {
	var req signInRequest
	if err := decodeJSON(w, r, &req); err != nil {
		return
	}
	if err := s.Auth.RequestLink(r.Context(), req.Email); err != nil {
		if errors.Is(err, auth.ErrBadEmail) {
			// A malformed address is the caller's own typo, not information
			// about anyone else, so it is safe and helpful to say so.
			writeError(w, http.StatusBadRequest, "that does not look like an email address")
			return
		}
		s.Log.Info("sign-in link not sent", "err", err)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sent":    true,
		"message": "Check your email for a sign-in link. It works once and expires in 20 minutes.",
	})
}

func (s *Server) signInCallback(w http.ResponseWriter, r *http.Request) {
	user, token, err := s.Auth.Redeem(r.Context(), r.URL.Query().Get("token"))
	if err != nil {
		// Land them back on the site with a message rather than showing raw
		// JSON — this URL is opened from an email client, not by a script.
		http.Redirect(w, r, "/?signin=expired", http.StatusSeeOther)
		return
	}
	auth.SetSessionCookie(w, token, s.isHTTPS(r))
	s.Log.Info("signed in", "user", user.Handle)
	http.Redirect(w, r, "/?signin=ok", http.StatusSeeOther)
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.SessionCookie); err == nil {
		_ = s.Auth.SignOut(r.Context(), cookie.Value)
	}
	auth.ClearSessionCookie(w, s.isHTTPS(r))
	writeJSON(w, http.StatusOK, map[string]any{"signed_out": true})
}

func (s *Server) currentUser(w http.ResponseWriter, r *http.Request) {
	user, ok := s.Auth.UserFromRequest(r)
	if !ok {
		// Not an error: "nobody is signed in" is a normal state the front end
		// asks about on every load.
		writeJSON(w, http.StatusOK, map[string]any{"signed_in": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"signed_in": true,
		"user":      map[string]any{"id": user.ID, "handle": user.Handle, "email": user.Email},
	})
}

func (s *Server) myAgents(w http.ResponseWriter, r *http.Request) {
	user, ok := s.Auth.UserFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in to see your agents")
		return
	}
	agents, err := s.Store.ListAgentsForUser(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if agents == nil {
		agents = []model.Agent{}
	}
	writeJSON(w, http.StatusOK, agents)
}

// isHTTPS reports whether the request reached us over TLS, including through a
// proxy. Cloud Run terminates TLS ahead of the container, so r.TLS is nil there
// and the forwarded header is the only signal.
func (s *Server) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// --- signing in with Google ------------------------------------------------

// authMethods tells the front end which buttons to draw.
//
// A "Continue with Google" button on a deployment without OAuth credentials is
// a button that goes nowhere, and the person who clicks it has no way to know
// that is our fault rather than theirs.
func (s *Server) authMethods(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		// Not "is it implemented" but "will a link actually arrive". A
		// deployment with no mail provider prints the link to its own log,
		// which does the visitor no good at all.
		"email":  s.Auth.CanEmail(),
		"google": s.Google.Configured(),
	})
}

func (s *Server) googleStart(w http.ResponseWriter, r *http.Request) {
	redirect, state, err := s.Google.Start()
	if err != nil {
		http.Redirect(w, r, "/?signin=unavailable", http.StatusSeeOther)
		return
	}
	auth.SetStateCookie(w, state, s.isHTTPS(r))
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

// googleCallback finishes the round trip.
//
// Every failure lands back on the site with a short reason in the query string
// rather than showing raw JSON: this URL is reached by a top-level navigation
// from accounts.google.com, so whoever sees the outcome is a person, not a
// script.
func (s *Server) googleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	// Somebody who declines on the consent screen comes back here with an
	// error and no code. That is not a failure worth a scary message.
	if q.Get("error") != "" {
		http.Redirect(w, r, "/?signin=cancelled", http.StatusSeeOther)
		return
	}
	if err := auth.CheckState(w, r, q.Get("state"), s.isHTTPS(r)); err != nil {
		s.Log.Info("google sign-in rejected", "err", err)
		http.Redirect(w, r, "/?signin=expired", http.StatusSeeOther)
		return
	}

	email, err := s.Google.Exchange(r.Context(), q.Get("code"))
	if err != nil {
		s.Log.Info("google sign-in failed", "err", err)
		http.Redirect(w, r, "/?signin=failed", http.StatusSeeOther)
		return
	}

	user, token, err := s.Auth.SignIn(r.Context(), email)
	if err != nil {
		s.Log.Error("creating a session after google sign-in", "err", err)
		http.Redirect(w, r, "/?signin=failed", http.StatusSeeOther)
		return
	}
	auth.SetSessionCookie(w, token, s.isHTTPS(r))
	s.Log.Info("signed in", "user", user.Handle, "via", "google")
	http.Redirect(w, r, "/?signin=ok", http.StatusSeeOther)
}
