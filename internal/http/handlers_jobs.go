package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/jobs"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

type runRequest struct {
	Lines       string   `json:"lines"`      // pasted inputs, resolved and saved as targets first
	TargetIDs   []int64  `json:"target_ids"` // existing targets
	All         bool     `json:"all"`        // every enabled YouTube target
	CheckTypes  []string `json:"check_types"`
	Regions     []string `json:"regions"`
	Concurrency int      `json:"concurrency"`
	Tags        string   `json:"tags"`
	Headed      bool     `json:"headed"`
}

// runNote reports a pasted line that won't be part of the run.
type runNote struct {
	Input   string `json:"input"`
	Message string `json:"message"`
}

// resolveRunTargets turns a run request's pasted lines, target IDs and "all"
// into target IDs, saving new lines as targets. It writes an error response
// and returns ok=false when the request can't go ahead.
func (s *Server) resolveRunTargets(w http.ResponseWriter, r *http.Request, req runRequest) (ids []int64, notes []runNote, ok bool) {
	if len(req.TargetIDs) > jobs.MaxTasksPerJob {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many targets"})
		return nil, nil, false
	}
	ids = append([]int64(nil), req.TargetIDs...)
	if req.All {
		all, err := s.st.EnabledTargetIDsAll(r.Context())
		if err != nil {
			s.serverError(w, r, err)
			return nil, nil, false
		}
		ids = append(ids, all...)
	}
	if strings.TrimSpace(req.Lines) != "" {
		if n := len(parse.Lines(req.Lines)); n > 500 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("%d lines; paste at most 500 at a time", n)})
			return nil, nil, false
		}
		tags := strings.TrimSpace(req.Tags)
		if len(tags) > maxTagsLen {
			tags = tags[:maxTagsLen]
		}
		res, err := s.yt.AddLines(r.Context(), req.Lines, tags)
		if err != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
			return nil, nil, false
		}
		s.auditAdd(r, res)
		for _, a := range res {
			switch {
			case len(a.PlaylistTargetIDs) > 0:
				ids = append(ids, a.PlaylistTargetIDs...)
			case (a.Status == "added" || a.Status == "exists") && a.TargetID > 0:
				ids = append(ids, a.TargetID)
			case a.Status == "choose":
				notes = append(notes, runNote{a.Input, "several channels match this name — pick the right one on the Targets page, then run it"})
			case a.Status == "error":
				notes = append(notes, runNote{a.Input, a.Message})
			}
		}
	}
	return ids, notes, true
}

// apiRunJob creates a job from pasted lines and/or target IDs.
func (s *Server) apiRunJob(w http.ResponseWriter, r *http.Request) {
	var req runRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	ids, notes, ok := s.resolveRunTargets(w, r, req)
	if !ok {
		return
	}
	sess := auth.FromContext(r.Context())
	id, err := s.jobs.Submit(r.Context(), jobs.SubmitRequest{
		Source: "manual", CreatedBy: sess.UserID, TargetIDs: ids,
		CheckTypes: req.CheckTypes, Regions: req.Regions, Concurrency: req.Concurrency, Headed: req.Headed,
	})
	if errors.Is(err, jobs.ErrNothingToRun) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Nothing to run: no line resolved to a target.", "notes": notes})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error(), "notes": notes})
		return
	}
	_ = s.st.Audit(r.Context(), sess.UserID, "job_started", map[string]any{"job": id, "targets": len(ids), "check_types": req.CheckTypes})
	writeJSON(w, http.StatusOK, map[string]any{"job_id": id, "notes": notes})
}

func jobIDParam(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) apiJobs(w http.ResponseWriter, r *http.Request) {
	list, err := s.st.ListJobs(r.Context(), 20)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *Server) jobSnapshot(r *http.Request, id int64) (map[string]any, error) {
	j, err := s.st.JobByID(r.Context(), id)
	if err != nil {
		return nil, err
	}
	tasks, err := s.st.JobTasks(r.Context(), id)
	if err != nil {
		return nil, err
	}
	if tasks == nil {
		tasks = []store.TaskView{}
	}
	return map[string]any{"job": j, "tasks": tasks}, nil
}

func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	id, ok := jobIDParam(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	snap, err := s.jobSnapshot(r, id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// apiJobEvents streams a job's progress as Server-Sent Events: one "snapshot"
// event with every task, then "progress" events with the tasks that changed.
func (s *Server) apiJobEvents(w http.ResponseWriter, r *http.Request) {
	id, ok := jobIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// Subscribe before the snapshot so nothing between the two is missed.
	ch, unsub := s.jobs.Subscribe(id)
	defer unsub()
	snap, err := s.jobSnapshot(r, id)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	send := func(event string, v any) bool {
		b, err := json.Marshal(v)
		if err != nil {
			return false
		}
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if !send("snapshot", snap) {
		return
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case ev := <-ch:
			if ev.Resync {
				snap, err := s.jobSnapshot(r, id)
				if err != nil || !send("snapshot", snap) {
					return
				}
				continue
			}
			if !send("progress", ev) {
				return
			}
		}
	}
}

func (s *Server) apiJobCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := jobIDParam(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	err := s.jobs.Cancel(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "this run has already finished"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "job_cancelled", map[string]any{"job": id})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiJobRetry(w http.ResponseWriter, r *http.Request) {
	id, ok := jobIDParam(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	n, err := s.jobs.Retry(r.Context(), id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if n > 0 {
		_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "job_retried", map[string]any{"job": id, "tasks": n})
	}
	writeJSON(w, http.StatusOK, map[string]any{"retried": n})
}

// submitCheck queues an API check of the given targets (Targets page buttons).
func (s *Server) submitCheck(r *http.Request, ids []int64) (int64, error) {
	return s.jobs.Submit(r.Context(), jobs.SubmitRequest{
		Source: "manual", CreatedBy: auth.FromContext(r.Context()).UserID, TargetIDs: ids,
		CheckTypes: []string{jobs.CheckAPI}, Concurrency: 4,
	})
}
