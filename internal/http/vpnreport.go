package server

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"geopulse/internal/auth"
	"geopulse/internal/store"
)

// The VPN connections report: every stay of the local agent at a location
// (from Location history / the audit log), with totals per location.

// vpnSession is one connection: from its audit entry until the next one.
type vpnSession struct {
	ID                   int64  // the audit entry, for its note
	Note                 string // your note, e.g. "Proton US-MI#7"
	Location, Region, IP string
	Start, End           int64 // End is now (or last seen) for the open session
	Seconds              int64 // inside the report period
	Reconnect, Open      bool
	Duration             string
}

// vpnLocationTotal sums the sessions at one location.
type vpnLocationTotal struct {
	Location, Region     string
	Sessions, Reconnects int
	Seconds, Longest     int64
	Last                 int64
	Total, LongestText   string
	Share                int // percent of tracked time, rounded
}

type vpnReport struct {
	Days       string // "1", "7", "30", "90" or "all"
	Periods    []vpnPeriod
	Since, Now int64
	Sessions   []vpnSession // newest first
	Locations  []vpnLocationTotal
	Tracked    string
	Countries  int
	Reconnects int
	Current    *vpnSession
	FirstAt    int64 // first recorded entry, 0 if none
}

type vpnPeriod struct{ Value, Label string }

var vpnPeriods = []vpnPeriod{{"1", "Last 24 hours"}, {"7", "Last 7 days"}, {"30", "Last 30 days"}, {"90", "Last 90 days"}, {"all", "Everything (365 days kept)"}}

// buildVPNReport turns location changes (newest first) into sessions and totals
// for the period [since, now]. openEnd gives, per agent, when its latest
// session ends: now while it's online, its last contact when it's not.
func buildVPNReport(changes []store.LocationChange, since, now int64, openEnd map[string]int64) vpnReport {
	rep := vpnReport{Since: since, Now: now}
	// Oldest first. LocationHistory is newest first, so reverse before the
	// stable sort to keep entries from the same second in recorded order.
	c := make([]store.LocationChange, len(changes))
	for i, x := range changes {
		c[len(changes)-1-i] = x
	}
	sort.SliceStable(c, func(i, j int) bool { return c[i].At < c[j].At })
	if len(c) > 0 {
		rep.FirstAt = c[0].At
	}
	// End of each entry = the next entry of the same agent.
	next := map[string]int64{}
	ends := make([]int64, len(c))
	for i := len(c) - 1; i >= 0; i-- {
		if e, ok := next[c[i].Agent]; ok {
			ends[i] = e
		} else if e, ok := openEnd[c[i].Agent]; ok && e >= c[i].At {
			ends[i] = e
		} else {
			ends[i] = now
		}
		next[c[i].Agent] = c[i].At
	}
	byLoc := map[string]*vpnLocationTotal{}
	countries := map[string]bool{}
	var tracked int64
	for i, ch := range c {
		_, offline := openEnd[ch.Agent]
		open := isLast(c, i) && !offline // still connected
		start, end := max(ch.At, since), min(ends[i], now)
		if end < start || (end == start && ch.At < since) {
			continue // outside the period
		}
		secs := max(end-start, 0)
		s := vpnSession{ID: ch.ID, Note: ch.Note, Location: ch.ToPlace(), Region: ch.Region, IP: ch.IP, Start: ch.At, End: ends[i],
			Seconds: secs, Reconnect: ch.Reconnect, Open: open, Duration: humanDuration(secs)}
		rep.Sessions = append(rep.Sessions, s)
		key := ch.To + "\x00" + ch.Region
		t := byLoc[key]
		if t == nil {
			t = &vpnLocationTotal{Location: ch.ToPlace(), Region: ch.Region}
			byLoc[key] = t
		}
		if ch.State != "" {
			// Entries from before states were recorded are grouped with the
			// same city, under its name with the state.
			t.Location = ch.ToPlace()
		}
		t.Sessions++
		if ch.Reconnect {
			t.Reconnects++
			rep.Reconnects++
		}
		t.Seconds += secs
		t.Longest = max(t.Longest, secs)
		t.Last = max(t.Last, ch.At)
		tracked += secs
		if cc := strings.TrimPrefix(ch.Region, "local-"); cc != "" && cc != ch.Region {
			countries[cc] = true
		}
	}
	// Newest first; the open session is the current one.
	for i, j := 0, len(rep.Sessions)-1; i < j; i, j = i+1, j-1 {
		rep.Sessions[i], rep.Sessions[j] = rep.Sessions[j], rep.Sessions[i]
	}
	for i := range rep.Sessions {
		if rep.Sessions[i].Open && rep.Current == nil {
			rep.Current = &rep.Sessions[i]
		}
	}
	for _, t := range byLoc {
		t.Total, t.LongestText = humanDuration(t.Seconds), humanDuration(t.Longest)
		if tracked > 0 {
			t.Share = int((t.Seconds*100 + tracked/2) / tracked)
		}
		rep.Locations = append(rep.Locations, *t)
	}
	sort.Slice(rep.Locations, func(i, j int) bool {
		a, b := rep.Locations[i], rep.Locations[j]
		if a.Seconds != b.Seconds {
			return a.Seconds > b.Seconds
		}
		return a.Location < b.Location
	})
	rep.Tracked, rep.Countries = humanDuration(tracked), len(countries)
	return rep
}

// isLast reports whether c[i] is its agent's latest entry.
func isLast(c []store.LocationChange, i int) bool {
	for _, x := range c[i+1:] {
		if x.Agent == c[i].Agent {
			return false
		}
	}
	return true
}

// vpnReportPage serves /admin/vpn (HTML) and /admin/vpn?format=csv.
func (s *Server) vpnReportPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	days := r.URL.Query().Get("days")
	now := time.Now().Unix()
	var since int64
	switch days {
	case "1", "7", "30", "90":
		n, _ := strconv.Atoi(days)
		since = now - int64(n)*86400
	default:
		days = "all"
	}
	changes, err := s.st.LocationHistory(ctx, 100000)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	agents, err := s.st.ListAgents(ctx)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	openEnd := map[string]int64{}
	for _, a := range agents {
		if a.Status != "online" && a.LastSeenAt != nil {
			openEnd[a.Name] = *a.LastSeenAt
		}
	}
	rep := buildVPNReport(changes, since, now, openEnd)
	rep.Days, rep.Periods = days, vpnPeriods

	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="vpn-connections-%s-%s.csv"`, days, time.Now().Format("2006-01-02")))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"connected", "ended", "location", "region", "ip", "kind", "seconds", "duration", "note"})
		for _, x := range rep.Sessions {
			end, kind := time.Unix(x.End, 0).Local().Format("2006-01-02 15:04:05"), "move"
			if x.Open {
				end = ""
			}
			if x.Reconnect {
				kind = "reconnect"
			}
			_ = cw.Write([]string{time.Unix(x.Start, 0).Local().Format("2006-01-02 15:04:05"), end, x.Location, x.Region, x.IP, kind,
				strconv.FormatInt(x.Seconds, 10), x.Duration, x.Note})
		}
		cw.Flush()
		return
	}
	s.render(w, r, http.StatusOK, "admin/vpn.html", s.page(r, "VPN connections", "admin", rep))
}

// vpnNoteSave saves the note on one connection, then returns to the report.
func (s *Server) vpnNoteSave(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	note := r.PostFormValue("note")
	if err := s.st.SetLocationNote(r.Context(), id, note); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			http.NotFound(w, r)
			return
		}
		s.serverError(w, r, err)
		return
	}
	_ = s.st.Audit(r.Context(), auth.FromContext(r.Context()).UserID, "vpn_note_saved",
		map[string]any{"connection": id, "note": strings.Join(strings.Fields(note), " ")})
	days := r.PostFormValue("days")
	switch days {
	case "1", "7", "30", "90", "all":
	default:
		days = "all"
	}
	http.Redirect(w, r, fmt.Sprintf("/admin/vpn?days=%s#conn-%d", days, id), http.StatusSeeOther)
}
