package server

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"geopulse/internal/store"
)

// statusRank orders statuses from worst to best; the worst one wins a cell.
var statusRank = map[string]int{"fail": 0, "error": 1, "warn": 2, "ok": 3, "skipped": 4}

func worse(a, b string) string {
	ra, ok := statusRank[a]
	if !ok {
		ra = 9
	}
	rb, ok := statusRank[b]
	if !ok {
		rb = 9
	}
	if rb < ra {
		return b
	}
	return a
}

// sortRegions puts "central" (the API checks) first, then regions by name.
func sortRegions(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for r := range set {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i] == "central") != (out[j] == "central") {
			return out[i] == "central"
		}
		return out[i] < out[j]
	})
	return out
}

type statusRow struct {
	store.TargetRow
	// Regions maps a region to the worst of its newest results (one per check type).
	Regions map[string]string `json:"regions"`
}

// regionWindow is how far back the per-region status columns look.
const regionWindow = 30 * 24 * time.Hour

// apiStatus feeds the dashboard's Latest status grid: one row per enabled
// target with a status per region.
func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	rows, err := s.st.ListTargets(r.Context(), true)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	latest, err := s.st.LatestByRegion(r.Context(), time.Now().Add(-regionWindow).Unix())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	cells := map[int64]map[string]string{}
	seen := map[string]bool{}
	for _, l := range latest {
		m := cells[l.TargetID]
		if m == nil {
			m = map[string]string{}
			cells[l.TargetID] = m
		}
		if cur, ok := m[l.Region]; ok {
			m[l.Region] = worse(cur, l.Status)
		} else {
			m[l.Region] = l.Status
		}
	}
	out := make([]statusRow, 0, len(rows))
	for _, t := range rows {
		m := cells[t.ID]
		if m == nil {
			m = map[string]string{}
		}
		// The row's status is the worst of its region cells, so it never
		// disagrees with them; targets without recent results keep their latest.
		overall := ""
		for reg, st := range m {
			seen[reg] = true
			if overall == "" {
				overall = st
			} else {
				overall = worse(overall, st)
			}
		}
		if overall != "" {
			t.Status = overall
		}
		out = append(out, statusRow{TargetRow: t, Regions: m})
	}
	writeJSON(w, http.StatusOK, map[string]any{"rows": out, "regions": sortRegions(seen)})
}

// chartRange picks the bucket size for a time range.
func chartRange(hours int) (step string, n int) {
	switch {
	case hours <= 24:
		return "hour", 24
	case hours <= 168:
		return "6h", 28
	default:
		return "day", hours / 24
	}
}

// bucketStart aligns t (local time) to the start of its bucket.
func bucketStart(t time.Time, step string) time.Time {
	t = t.Local()
	switch step {
	case "day":
		return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.Local)
	case "6h":
		return time.Date(t.Year(), t.Month(), t.Day(), t.Hour()-t.Hour()%6, 0, 0, 0, time.Local)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.Local)
}

// chartBuckets returns the bucket start times for a range, oldest first,
// ending with the bucket that holds now. Stepping back via bucketStart keeps
// the buckets aligned across daylight-saving changes.
func chartBuckets(now time.Time, hours int) []time.Time {
	step, n := chartRange(hours)
	starts := make([]time.Time, n)
	t := bucketStart(now, step)
	for i := n - 1; i >= 0; i-- {
		starts[i] = t
		switch step {
		case "day":
			t = bucketStart(t.AddDate(0, 0, -1).Add(2*time.Hour), "day")
		case "6h":
			t = bucketStart(t.Add(-5*time.Hour-30*time.Minute), "6h")
		default:
			t = bucketStart(t.Add(-30*time.Minute), "hour")
		}
	}
	return starts
}

// percentile uses the nearest-rank method on sorted values.
func percentile(sorted []int, p float64) int {
	if len(sorted) == 0 {
		return 0
	}
	k := int(p*float64(len(sorted))+0.999999) - 1
	if k < 0 {
		k = 0
	}
	if k >= len(sorted) {
		k = len(sorted) - 1
	}
	return sorted[k]
}

type chartData struct {
	Hours    int                `json:"hours"`
	Step     string             `json:"step"`
	Buckets  []int64            `json:"buckets"` // bucket start times (unix)
	Regions  []string           `json:"regions"`
	Checks   map[string][]int   `json:"checks"`   // region -> checks per bucket
	Failures map[string][]int   `json:"failures"` // region -> fail/error results per bucket
	P50      map[string][]*int  `json:"p50"`      // region -> median latency per bucket (null = no data)
	P95      map[string][]*int  `json:"p95"`
	Total    int                `json:"total"`
	Capped   bool               `json:"capped"`
	lat      map[string][][]int // region -> latencies per bucket (working data)
}

func buildCharts(points []store.ResultPoint, hours int, now time.Time) chartData {
	step, _ := chartRange(hours)
	d := chartData{Hours: hours, Step: step, Checks: map[string][]int{}, Failures: map[string][]int{},
		P50: map[string][]*int{}, P95: map[string][]*int{}, lat: map[string][][]int{}, Total: len(points)}
	starts := chartBuckets(now, hours)
	index := map[int64]int{}
	for i, t := range starts {
		d.Buckets = append(d.Buckets, t.Unix())
		index[t.Unix()] = i
	}
	seen := map[string]bool{}
	for _, p := range points {
		i, ok := index[bucketStart(time.Unix(p.CreatedAt, 0), step).Unix()]
		if !ok {
			continue
		}
		if !seen[p.Region] {
			seen[p.Region] = true
			d.Checks[p.Region] = make([]int, len(starts))
			d.Failures[p.Region] = make([]int, len(starts))
			d.lat[p.Region] = make([][]int, len(starts))
		}
		d.Checks[p.Region][i]++
		if p.Status == "fail" || p.Status == "error" {
			d.Failures[p.Region][i]++
		}
		if p.LatencyMS != nil && *p.LatencyMS >= 0 {
			d.lat[p.Region][i] = append(d.lat[p.Region][i], *p.LatencyMS)
		}
	}
	d.Regions = sortRegions(seen)
	for reg, buckets := range d.lat {
		p50, p95 := make([]*int, len(buckets)), make([]*int, len(buckets))
		for i, v := range buckets {
			if len(v) == 0 {
				continue
			}
			sort.Ints(v)
			a, b := percentile(v, 0.50), percentile(v, 0.95)
			p50[i], p95[i] = &a, &b
		}
		d.P50[reg], d.P95[reg] = p50, p95
	}
	return d
}

func chartHours(r *http.Request) int {
	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	switch hours {
	case 24, 168, 720:
		return hours
	}
	return 24
}

// apiCharts feeds the dashboard charts: checks, failures and latency per region over time.
func (s *Server) apiCharts(w http.ResponseWriter, r *http.Request) {
	hours := chartHours(r)
	now := time.Now()
	// Read from the start of the first bucket so it isn't half empty.
	since := chartBuckets(now, hours)[0]
	points, err := s.st.ResultPoints(r.Context(), since.Unix())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := buildCharts(points, hours, now)
	d.Capped = len(points) >= store.MaxChartPoints
	writeJSON(w, http.StatusOK, d)
}

type geoChecked struct {
	Country   string `json:"country"` // ISO code where the agent's IP was
	City      string `json:"city"`
	Region    string `json:"region"`
	CheckType string `json:"check_type"`
	Status    string `json:"status"`
	Summary   string `json:"summary"`
	CreatedAt int64  `json:"created_at"`
}

// apiGeo returns one target's YouTube geo matrix for the world map, plus the
// countries its regional checks (agents, VPN) actually ran from.
func (s *Server) apiGeo(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadDetail(r)
	if errors.Is(err, store.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "target not found"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	checked := []geoChecked{}
	for _, row := range d.Regional {
		if row.Country == "" {
			continue
		}
		checked = append(checked, geoChecked{Country: strings.ToUpper(row.Country), City: row.City, Region: row.Region,
			CheckType: row.CheckType, Status: row.Status, Summary: row.Summary, CreatedAt: row.CreatedAt})
	}
	out := map[string]any{
		"target":    map[string]any{"id": d.Target.ID, "name": d.Target.DisplayName, "url": d.Target.URL},
		"has_geo":   len(d.Geo) > 0,
		"countries": d.Geo,
		"available": d.Available,
		"blocked":   len(d.Blocked),
		"checked":   checked,
	}
	if d.Latest != nil {
		out["checked_at"] = d.Latest.CreatedAt
	}
	writeJSON(w, http.StatusOK, out)
}

// targetDrawer renders the dashboard's drill-down drawer for one target.
func (s *Server) targetDrawer(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadDetail(r)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "target not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.partial(w, r, "target-drawer", d)
}
