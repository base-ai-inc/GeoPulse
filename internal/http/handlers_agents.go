package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/agents"
	"geopulse/internal/auth"
	"geopulse/internal/store"
)

func (s *Server) adminAddAgent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	name := strings.TrimSpace(r.PostFormValue("name"))
	base, err := agents.ValidateURL(r.PostFormValue("base_url"))
	if err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	if name == "" {
		name = base
	}
	if len(name) > 80 {
		s.renderAdmin(w, r, http.StatusBadRequest, "Agent name is too long (max 80 characters).")
		return
	}
	autoSleep := r.PostFormValue("auto_sleep") == "on" || agents.AutoSleepFor(base)
	id, err := s.st.CreateAgent(ctx, name, base, "", autoSleep)
	if errors.Is(err, store.ErrDuplicate) {
		s.renderAdmin(w, r, http.StatusBadRequest, "That agent URL is already registered.")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "agent_added", map[string]any{"id": id, "url": base})
	if a, err := s.st.AgentByID(ctx, id); err == nil {
		_ = s.agents.Ping(ctx, *a) // fills in region and location; failure shows in the list
	}
	http.Redirect(w, r, "/admin?ok=agent_added#agents", http.StatusSeeOther)
}

func (s *Server) agentFromURL(w http.ResponseWriter, r *http.Request) (*store.Agent, bool) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	a, err := s.st.AgentByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return a, true
}

func (s *Server) adminUpdateAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromURL(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	if name == "" || len(name) > 80 {
		s.renderAdmin(w, r, http.StatusBadRequest, "Agent name is required (max 80 characters).")
		return
	}
	if err := s.st.UpdateAgent(r.Context(), a.ID, name, r.PostFormValue("enabled") == "on", r.PostFormValue("auto_sleep") == "on"); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "agent_updated", map[string]any{"id": a.ID})
	http.Redirect(w, r, "/admin?ok=agent_saved#agents", http.StatusSeeOther)
}

// adminPingAgent pings on demand — this does wake an agent that sleeps when idle.
func (s *Server) adminPingAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromURL(w, r)
	if !ok {
		return
	}
	if err := s.agents.Ping(r.Context(), *a); err != nil {
		s.renderAdmin(w, r, http.StatusBadGateway, "Agent "+a.Name+" did not answer: "+err.Error())
		return
	}
	http.Redirect(w, r, "/admin?ok=agent_pinged#agents", http.StatusSeeOther)
}

// adminLocateAgent makes an agent look its location up now, e.g. right
// after switching a VPN app to another country.
func (s *Server) adminLocateAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromURL(w, r)
	if !ok {
		return
	}
	h, err := s.agents.Locate(r.Context(), *a)
	if err != nil {
		s.renderAdmin(w, r, http.StatusBadGateway, "Agent "+a.Name+" did not answer: "+err.Error())
		return
	}
	if h.Country == "" {
		s.renderAdmin(w, r, http.StatusBadGateway, "Agent "+a.Name+" couldn't look up its location (the IP lookup failed). Check the internet/VPN connection and try again.")
		return
	}
	http.Redirect(w, r, "/admin?ok=agent_located#agents", http.StatusSeeOther)
}

func (s *Server) adminDeleteAgent(w http.ResponseWriter, r *http.Request) {
	a, ok := s.agentFromURL(w, r)
	if !ok {
		return
	}
	if err := s.st.DeleteAgent(r.Context(), a.ID); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "agent_deleted", map[string]any{"id": a.ID, "url": a.BaseURL})
	http.Redirect(w, r, "/admin?ok=agent_deleted#agents", http.StatusSeeOther)
}

// screenshot serves a render screenshot to signed-in users.
func (s *Server) screenshot(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	res, err := s.st.ResultByID(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	path, err := s.agents.ScreenshotFile(res.ScreenshotPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, path)
}

// adminAddFlyAgents registers one agent per ticked region of a Fly.io app.
func (s *Server) adminAddFlyAgents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app := r.PostFormValue("app")
	res, err := s.agents.AddFlyAgents(ctx, app, r.PostForm["region"])
	if err != nil {
		s.renderAdmin(w, r, http.StatusBadRequest, capitalize(err.Error())+".")
		return
	}
	var added []string
	problems := false
	for _, x := range res {
		if x.Added {
			added = append(added, x.Region)
		}
		problems = problems || x.Err != ""
	}
	_ = s.st.Audit(ctx, auth.FromContext(ctx).UserID, "fly_agents_added", map[string]any{"app": app, "regions": added})
	key := "fly_added"
	switch {
	case len(added) == 0:
		key = "fly_none_new"
	case problems:
		key = "fly_added_problems"
	}
	http.Redirect(w, r, "/admin?ok="+key+"#agents", http.StatusSeeOther)
}
