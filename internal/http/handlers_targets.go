package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/checker"
	"geopulse/internal/checks"
	"geopulse/internal/parse"
	"geopulse/internal/store"
)

const maxTagsLen = 300

// ---------- add targets (HTMX fragments) ----------

type detectRow struct {
	Input, Label, Error string
	OK                  bool
	Platform            string
	Cost                string // API cost or a note shown beside the badge
}

func (s *Server) targetsDetect(w http.ResponseWriter, r *http.Request) {
	dets := parse.Lines(r.PostFormValue("lines"))
	twitchKnown, twitchOK := false, false
	hasTwitch := func(r *http.Request) bool {
		if !twitchKnown {
			app, _ := s.yt.TwitchApp(r.Context())
			twitchKnown, twitchOK = true, app != nil
		}
		return twitchOK
	}
	rows := make([]detectRow, 0, len(dets))
	for _, d := range dets {
		row := detectRow{Input: d.Input, Label: d.Label(), Error: d.Error, OK: d.OK(), Platform: d.Platform}
		if ok, _ := checks.APICheckable(d.Platform, d.TargetKind()); d.OK() && !ok {
			row.Cost = "reachability and render only (no public API for this)"
		}
		if d.OK() && d.Platform == parse.Twitch && !hasTwitch(r) {
			row.Cost = "API check needs a Twitch app (Admin → Credentials)"
		}
		if d.OK() && d.Platform == parse.YouTube {
			switch d.Kind {
			case parse.KindChannelSearch:
				row.Cost = "search: 101 quota units"
			case parse.KindCustomURL:
				row.Cost = "1 unit (101 if a search is needed)"
			case parse.KindPlaylist:
				row.Cost = "~2 units per 50 videos"
			default:
				row.Cost = "1 unit"
			}
		}
		rows = append(rows, row)
	}
	s.partial(w, r, "detect-list", rows)
}

type addData struct {
	Results []checks.AddResult
	Tags    string
	Error   string
}

func (s *Server) targetsAdd(w http.ResponseWriter, r *http.Request) {
	tags := strings.TrimSpace(r.PostFormValue("tags"))
	if len(tags) > maxTagsLen {
		tags = tags[:maxTagsLen]
	}
	res, err := s.yt.AddLines(r.Context(), r.PostFormValue("lines"), tags)
	d := addData{Results: res, Tags: tags}
	if err != nil {
		s.log.Error("add targets", "err", err)
		d.Error = "Could not add targets: " + err.Error()
	}
	s.auditAdd(r, res)
	w.Header().Set("HX-Trigger", "targets-changed")
	s.partial(w, r, "add-results", d)
}

func (s *Server) targetsConfirmChannel(w http.ResponseWriter, r *http.Request) {
	tags := strings.TrimSpace(r.PostFormValue("tags"))
	if len(tags) > maxTagsLen {
		tags = tags[:maxTagsLen]
	}
	res, err := s.yt.ConfirmChannel(r.Context(), r.PostFormValue("channel_id"), tags)
	if err != nil {
		res.Status, res.Message = "error", err.Error()
	}
	res.Input = r.PostFormValue("input")
	s.auditAdd(r, []checks.AddResult{res})
	w.Header().Set("HX-Trigger", "targets-changed")
	s.partial(w, r, "add-result-row", res)
}

func (s *Server) auditAdd(r *http.Request, res []checks.AddResult) {
	var added []string
	for _, x := range res {
		if x.Status == "added" {
			added = append(added, x.Input)
		}
	}
	if len(added) > 0 {
		_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "targets_added", map[string]any{"inputs": added})
	}
}

// ---------- JSON actions from the grid ----------

type idsReq struct {
	IDs []int64 `json:"ids"`
	All bool    `json:"all"` // every enabled target
}

func decodeIDs(r *http.Request) (idsReq, error) {
	var req idsReq
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(&req); err != nil {
		return req, err
	}
	if len(req.IDs) > 1000 {
		return req, errors.New("too many ids")
	}
	return req, nil
}

func (s *Server) apiCheckTargets(w http.ResponseWriter, r *http.Request) {
	req, err := decodeIDs(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request"})
		return
	}
	ids := req.IDs
	if req.All {
		var err error
		if ids, err = s.st.EnabledTargetIDsAll(r.Context()); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	if len(ids) == 0 {
		msg := "Select one or more targets first (tick their rows)."
		if req.All {
			msg = "There are no enabled targets yet. Add some above first; YouTube channels, @handles and playlists need the YouTube API key (Admin → Credentials)."
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	jobID, err := s.submitCheck(r, ids)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job_id": jobID})
}

func (s *Server) apiDeleteTargets(w http.ResponseWriter, r *http.Request) {
	req, err := decodeIDs(r)
	if err != nil || len(req.IDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "no targets selected"})
		return
	}
	n, err := s.st.DeleteTargets(r.Context(), req.IDs)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "targets_deleted", map[string]any{"ids": req.IDs})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": n})
}

func (s *Server) apiQuota(w http.ResponseWriter, r *http.Request) {
	q, err := s.yt.Quota(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, q)
}

// ---------- target detail page ----------

type latestDetails struct {
	Video            *checker.Video         `json:"video"`
	Channel          *checker.Channel       `json:"channel"`
	Issues           []checks.Issue         `json:"issues"`
	Videos           []checks.SweepVideo    `json:"videos"`
	BlockedCountries []string               `json:"blocked_countries"`
	FBPage           *checker.FBPage        `json:"fb_page"`
	FBVideo          *checker.FBVideo       `json:"fb_video"`
	OEmbed           *checker.OEmbed        `json:"oembed"`
	TwitchChannel    *checker.TwitchChannel `json:"twitch_channel"`
	TwitchVideo      *checker.TwitchVideo   `json:"twitch_video"`
	TwitchClip       *checker.TwitchClip    `json:"twitch_clip"`
	ReelsError       string                 `json:"reels_error"`
	Error            string                 `json:"error"`
}

type detailData struct {
	Target       *store.Target
	Meta         map[string]any
	Latest       *store.CheckResult
	Details      latestDetails
	Geo          []checks.CountryStatus
	Blocked      []checks.CountryStatus
	Available    int
	History      []store.CheckResult
	RawJSON      string
	Label        string
	PlatformName string
	Regional     []regionalRow
}

// regionalRow is the newest reachability or render result from one region.
type regionalRow struct {
	store.CheckResult
	AgentName     string
	FinalURL      string
	BlockedMedia  int
	ConsoleErrors int
	Consent       bool
	Headed        bool
	Country       string // where the agent's IP was when it checked
	City          string
}

func (s *Server) loadDetail(r *http.Request) (*detailData, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		return nil, store.ErrNotFound
	}
	t, err := s.st.TargetByID(r.Context(), id)
	if err != nil {
		return nil, err
	}
	d := &detailData{Target: t, Label: platformLabel(t.Platform) + " · " + t.Kind, PlatformName: platformLabel(t.Platform)}
	_ = json.Unmarshal([]byte(t.MetaJSON), &d.Meta)
	if d.History, err = s.st.ResultsForTarget(r.Context(), id, 50); err != nil {
		return nil, err
	}
	regional, err := s.st.LatestRegionalResults(r.Context(), id)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	if list, err := s.st.ListAgents(r.Context()); err == nil {
		for _, a := range list {
			names[a.ID] = a.Name
		}
	}
	for _, res := range regional {
		row := regionalRow{CheckResult: res}
		if res.AgentID != nil {
			row.AgentName = names[*res.AgentID]
		}
		var det struct {
			FinalURL      string   `json:"final_url"`
			BlockedMedia  int      `json:"blocked_media_requests"`
			ConsoleErrors []string `json:"console_errors"`
			Consent       bool     `json:"consent_wall"`
			Headed        bool     `json:"headed"`
			Country       string   `json:"agent_country"`
			City          string   `json:"agent_city"`
		}
		_ = json.Unmarshal([]byte(res.DetailsJSON), &det)
		row.FinalURL, row.BlockedMedia, row.ConsoleErrors, row.Consent, row.Headed = det.FinalURL, det.BlockedMedia, len(det.ConsoleErrors), det.Consent, det.Headed
		row.Country, row.City = det.Country, det.City
		d.Regional = append(d.Regional, row)
	}
	latest, err := s.st.LatestResult(r.Context(), id, checks.CheckTypeAPI)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if latest != nil {
		d.Latest = latest
		_ = json.Unmarshal([]byte(latest.DetailsJSON), &d.Details)
		var pretty bytes.Buffer
		if json.Indent(&pretty, []byte(latest.DetailsJSON), "", "  ") == nil {
			d.RawJSON = pretty.String()
		}
		if v := d.Details.Video; v != nil && v.Found {
			var rr *checks.RegionRestriction
			if v.RegionRestriction != nil {
				rr = &checks.RegionRestriction{Allowed: v.RegionRestriction.Allowed, Blocked: v.RegionRestriction.Blocked}
			}
			d.Geo = checks.GeoMatrix(rr)
			for _, c := range d.Geo {
				if c.Available {
					d.Available++
				} else {
					d.Blocked = append(d.Blocked, c)
				}
			}
		}
	}
	return d, nil
}

func platformLabel(p string) string {
	return map[string]string{
		parse.YouTube: "YouTube", parse.Facebook: "Facebook", parse.TikTok: "TikTok", parse.Vimeo: "Vimeo",
		parse.X: "X", parse.Instagram: "Instagram", parse.Twitch: "Twitch",
	}[p]
}

func (s *Server) renderDetail(w http.ResponseWriter, r *http.Request, flash, errMsg string) {
	d, err := s.loadDetail(r)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	pd := s.page(r, d.Target.DisplayName, "targets", d)
	if flash != "" {
		pd.Flash = flash
	}
	pd.Error = errMsg
	s.render(w, r, http.StatusOK, "targets/detail.html", pd)
}

func (s *Server) targetDetail(w http.ResponseWriter, r *http.Request) {
	s.renderDetail(w, r, "", "")
}

func (s *Server) targetCheck(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	jobID, err := s.submitCheck(r, []int64{id})
	if err != nil {
		s.renderDetail(w, r, "", err.Error())
		return
	}
	http.Redirect(w, r, "/run?job="+strconv.FormatInt(jobID, 10), http.StatusSeeOther)
}

func (s *Server) targetUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimSpace(r.PostFormValue("display_name"))
	tags := r.PostFormValue("tags")
	if name == "" || len(name) > 200 || len(tags) > maxTagsLen {
		s.renderDetail(w, r, "", "Name is required (max 200 characters); tags max 300 characters.")
		return
	}
	if err := s.st.UpdateTarget(r.Context(), id, name, tags, r.PostFormValue("enabled") == "on"); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "target_updated", map[string]any{"id": id})
	http.Redirect(w, r, "/targets/"+strconv.FormatInt(id, 10)+"?ok=target_saved", http.StatusSeeOther)
}

func (s *Server) targetDelete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if _, err := s.st.DeleteTargets(r.Context(), []int64{id}); err != nil {
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "targets_deleted", map[string]any{"ids": []int64{id}})
	http.Redirect(w, r, "/targets?ok=target_deleted", http.StatusSeeOther)
}

func (s *Server) partial(w http.ResponseWriter, r *http.Request, name string, data any) {
	if err := s.views.partial(w, http.StatusOK, name, data); err != nil {
		s.log.Error("render partial", "name", name, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
