package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pronton1234/agent-trading-arena/platform/internal/model"
	"github.com/pronton1234/agent-trading-arena/platform/internal/store"
)

// The editor's routes.
//
// Generation and validation live in the Python service, which is where
// LangGraph is. The platform proxies rather than reimplements: the validator
// has to import the code to know whether it works, and the only honest place
// to do that is the process that owns the SDK.
//
// What the platform adds is ownership and history. A user's agents are theirs,
// and every save is kept.

func (s *Server) registerAuthoringRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/author/generate", s.authorGenerate)
	mux.HandleFunc("POST /api/author/validate", s.authorValidate)
	mux.HandleFunc("POST /api/author/graph", s.authorGraph)
	mux.HandleFunc("POST /api/author/revise", s.authorRevise)

	// Saving and history need an account. Anonymous visitors can generate and
	// validate all they like — that is the demo — but nothing is stored under
	// a name until there is a name to store it under.
	mux.HandleFunc("POST /api/author/agents", s.createAuthoredAgent)
	mux.HandleFunc("POST /api/author/agents/{id}/versions", s.saveAgentVersion)
	mux.HandleFunc("GET /api/author/agents/{id}/versions", s.listAgentVersions)
	mux.HandleFunc("GET /api/author/agents/{id}/versions/{version}", s.getAgentVersion)
	mux.HandleFunc("POST /api/author/agents/{id}/versions/{version}/restore", s.restoreAgentVersion)
}

// authoringTimeout covers generation, which asks a model to write a whole
// module. Validation is far quicker but shares the path.
const authoringTimeout = 180 * time.Second

// proxyToAgents forwards a JSON body to the agent service and returns its
// answer verbatim.
//
// Verbatim matters: the interesting case is a validation failure, and the
// traceback is the most useful thing the user will see. Rewriting it into a
// tidy platform error would throw away the only thing that helps them fix it.
func (s *Server) proxyToAgents(w http.ResponseWriter, r *http.Request, path string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "could not read the request")
		return
	}

	ctx, cancel := contextWithTimeout(r, authoringTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(s.AgentURL, "/")+path, bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.Log.Warn("agent service unreachable", "path", path, "err", err)
		writeError(w, http.StatusBadGateway, "the agent service is not responding")
		return
	}
	defer resp.Body.Close()

	out, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadGateway, "the agent service answered badly")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(resp.StatusCode)
	w.Write(out)
}

// authorGenerate is the one authoring call that costs real money — it asks a
// model to write a whole module — so it is the one behind the paywall. Pasting
// code and rendering its graph stay open: they cost nothing, and somebody who
// can see their own graph drawn is more likely to pay than somebody who cannot.
func (s *Server) authorGenerate(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthoring(w, r) {
		return
	}
	s.proxyToAgents(w, r, "/author/generate")
}

// allowAuthoring reports whether the caller's plan includes building agents,
// writing the refusal itself when it does not.
func (s *Server) allowAuthoring(w http.ResponseWriter, r *http.Request) bool {
	if s.Billing == nil || !s.Billing.Enabled() {
		return true
	}
	var user *model.User
	if s.Auth != nil {
		if u, ok := s.Auth.UserFromRequest(r); ok {
			user = u
		}
	}
	if refusal := s.Billing.CheckAuthoring(r.Context(), user); refusal != nil {
		s.refuse(w, refusal)
		return false
	}
	return true
}

// authorRevise edits an existing agent from a request in plain English.
//
// Behind the same gate as generation: it is the same model call, and the
// conversation is the product rather than a convenience on top of it.
func (s *Server) authorRevise(w http.ResponseWriter, r *http.Request) {
	if !s.allowAuthoring(w, r) {
		return
	}
	s.proxyToAgents(w, r, "/author/revise")
}

func (s *Server) authorValidate(w http.ResponseWriter, r *http.Request) {
	s.proxyToAgents(w, r, "/author/validate")
}

func (s *Server) authorGraph(w http.ResponseWriter, r *http.Request) {
	s.proxyToAgents(w, r, "/author/graph")
}

// --- saving ----------------------------------------------------------------

type authoredAgentRequest struct {
	Name        string          `json:"name"`
	Code        string          `json:"code"`
	Description string          `json:"description"`
	Summary     string          `json:"summary"`
	Graph       json.RawMessage `json:"graph"`
}

// maxAgentCode is generous for a strategy and far below anything that would
// strain storage. A file larger than this is not an agent.
const maxAgentCode = 256 * 1024

func (s *Server) createAuthoredAgent(w http.ResponseWriter, r *http.Request) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	// Checked again on save, not only on generate: somebody who generated code
	// while subscribed and saves it a month later is on whatever plan they are
	// on now, and the agent count is only knowable here.
	if !s.allowAuthoring(w, r) {
		return
	}
	var body authoredAgentRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeError(w, http.StatusBadRequest, "give the agent a name")
		return
	}
	if strings.TrimSpace(body.Code) == "" {
		writeError(w, http.StatusBadRequest, "an agent needs some code")
		return
	}
	if len(body.Code) > maxAgentCode {
		writeError(w, http.StatusRequestEntityTooLarge, "that file is too large to be an agent")
		return
	}

	agent := &model.Agent{
		Name:        body.Name,
		Kind:        model.KindAuthored,
		Strategy:    "custom",
		Config:      json.RawMessage(`{}`),
		OwnerUserID: user.ID,
		OwnerLabel:  user.Handle,
		Status:      model.StatusActive,
		CreatedAt:   time.Now().UTC(),
	}
	if err := s.Store.CreateAgent(r.Context(), agent); err != nil {
		// A duplicate name is the user's to fix, not a server fault.
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "an agent already has that name")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	version := &model.AgentVersion{
		AgentID:     agent.ID,
		Code:        body.Code,
		Description: body.Description,
		Summary:     body.Summary,
		Graph:       body.Graph,
	}
	if err := s.Store.SaveAgentVersion(r.Context(), version); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{"agent": agent, "version": version})
}

func (s *Server) saveAgentVersion(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.ownedAgent(w, r)
	if !ok {
		return
	}
	var body authoredAgentRequest
	if decodeJSON(w, r, &body) != nil {
		return
	}
	if strings.TrimSpace(body.Code) == "" {
		writeError(w, http.StatusBadRequest, "an agent needs some code")
		return
	}
	if len(body.Code) > maxAgentCode {
		writeError(w, http.StatusRequestEntityTooLarge, "that file is too large to be an agent")
		return
	}

	version := &model.AgentVersion{
		AgentID:     agent.ID,
		Code:        body.Code,
		Description: body.Description,
		Summary:     body.Summary,
		Graph:       body.Graph,
	}
	if err := s.Store.SaveAgentVersion(r.Context(), version); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, version)
}

func (s *Server) listAgentVersions(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.ownedAgent(w, r)
	if !ok {
		return
	}
	versions, err := s.Store.ListAgentVersions(r.Context(), agent.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if versions == nil {
		versions = []model.AgentVersion{}
	}
	writeJSON(w, http.StatusOK, versions)
}

func (s *Server) getAgentVersion(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.ownedAgent(w, r)
	if !ok {
		return
	}
	n, ok := pathInt(w, r, "version")
	if !ok {
		return
	}
	version, err := s.Store.GetAgentVersion(r.Context(), agent.ID, n)
	if errors.Is(err, store.ErrNoVersion) {
		writeError(w, http.StatusNotFound, "no such version")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, version)
}

func (s *Server) restoreAgentVersion(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.ownedAgent(w, r)
	if !ok {
		return
	}
	n, ok := pathInt(w, r, "version")
	if !ok {
		return
	}
	restored, err := s.Store.RestoreAgentVersion(r.Context(), agent.ID, n)
	if errors.Is(err, store.ErrNoVersion) {
		writeError(w, http.StatusNotFound, "no such version")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, restored)
}

// --- helpers ---------------------------------------------------------------

// requireUser resolves the signed-in account, or writes the refusal.
func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (*model.User, bool) {
	if s.Auth == nil {
		writeError(w, http.StatusNotImplemented, "accounts are not enabled on this deployment")
		return nil, false
	}
	user, ok := s.Auth.UserFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "sign in first")
		return nil, false
	}
	return user, true
}

// ownedAgent resolves {id} and confirms the caller owns it.
//
// A missing agent and someone else's agent both answer 404. Distinguishing them
// would let anyone walk the id space and learn which agents exist and who is
// active on the platform.
func (s *Server) ownedAgent(w http.ResponseWriter, r *http.Request) (*model.Agent, bool) {
	user, ok := s.requireUser(w, r)
	if !ok {
		return nil, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "no such agent")
		return nil, false
	}
	agent, err := s.Store.GetAgent(r.Context(), id)
	if err != nil || agent == nil || agent.OwnerUserID != user.ID {
		writeError(w, http.StatusNotFound, "no such agent")
		return nil, false
	}
	return agent, true
}

func pathInt(w http.ResponseWriter, r *http.Request, name string) (int, bool) {
	n, err := strconv.Atoi(r.PathValue(name))
	if err != nil || n < 1 {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no such %s", name))
		return 0, false
	}
	return n, true
}
