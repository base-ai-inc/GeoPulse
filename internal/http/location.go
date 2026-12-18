package server

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"geopulse/internal/auth"
	"geopulse/internal/store"
)

// locationView is the local agent's current location for the top bar: where
// this PC's connection appears to be (it follows a VPN). nil when there is no
// local agent.
type locationView struct {
	City, Country, Region string
	Place                 string // "Chicago, Illinois, US"
	Known                 bool   // a fresh lookup with a country
	Reason                string // why it isn't known
	Admin                 bool   // link to Admin → Region agents
}

func (s *Server) localLocation(ctx context.Context, admin bool) *locationView {
	agents, err := s.st.ListAgents(ctx)
	if err != nil {
		return nil
	}
	for _, a := range agents {
		if !a.Enabled || !strings.HasPrefix(a.Region, "local") {
			continue
		}
		v := &locationView{City: a.City, Country: a.Country, Region: a.Region, Place: a.Place(), Admin: admin}
		switch {
		case a.Status != "online":
			v.Reason = "local agent " + a.Status
		case a.Country == "" || a.Region == "local":
			v.Reason = "location unknown"
		default:
			v.Known = true
		}
		return v
	}
	return nil
}

// locationPartial re-renders the top-bar location (polled every 60 s).
func (s *Server) locationPartial(w http.ResponseWriter, r *http.Request) {
	u := auth.FromContext(r.Context())
	v := s.localLocation(r.Context(), u.IsAdmin())
	if v == nil {
		w.WriteHeader(http.StatusOK)
		return
	}
	s.partial(w, r, "location-badge", v)
}

// locationRow is one stay at a location, for Admin → Region agents.
type locationRow struct {
	store.LocationChange
	For     string // how long it lasted, e.g. "3 h 12 min"
	Current bool   // still there
}

const locationHistoryRows = 50

func (s *Server) locationHistory(ctx context.Context) ([]locationRow, error) {
	h, err := s.st.LocationHistory(ctx, locationHistoryRows)
	if err != nil {
		return nil, err
	}
	out := make([]locationRow, len(h))
	until := time.Now().Unix()
	for i, c := range h {
		out[i] = locationRow{LocationChange: c, For: humanDuration(until - c.At), Current: i == 0}
		until = c.At
	}
	return out, nil
}

// humanDuration is a short length of time: "45 s", "12 min", "3 h 12 min", "2 d 4 h".
func humanDuration(sec int64) string {
	switch {
	case sec < 0:
		sec = 0
		fallthrough
	case sec < 60:
		return fmt.Sprintf("%d s", sec)
	case sec < 3600:
		return fmt.Sprintf("%d min", sec/60)
	case sec < 86400:
		if m := sec % 3600 / 60; m > 0 {
			return fmt.Sprintf("%d h %d min", sec/3600, m)
		}
		return fmt.Sprintf("%d h", sec/3600)
	}
	if h := sec % 86400 / 3600; h > 0 {
		return fmt.Sprintf("%d d %d h", sec/86400, h)
	}
	return fmt.Sprintf("%d d", sec/86400)
}

// sortAgentsBySeen puts the most recently seen agents first; never-seen
// agents go last, in their existing (region, name) order.
func sortAgentsBySeen(a []store.Agent) {
	seen := func(x store.Agent) int64 {
		if x.LastSeenAt == nil {
			return 0
		}
		return *x.LastSeenAt
	}
	sort.SliceStable(a, func(i, j int) bool { return seen(a[i]) > seen(a[j]) })
}
