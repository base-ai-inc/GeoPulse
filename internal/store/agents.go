package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// Agent statuses.
const (
	AgentUnknown  = "unknown"
	AgentOnline   = "online"
	AgentSleeping = "sleeping" // stopped by its platform when idle (not a failure)
	AgentDown     = "down"
)

type Agent struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	BaseURL     string `json:"base_url"`
	RouteRegion string `json:"route_region"` // sent as Fly-Prefer-Region; empty = the URL is this agent alone
	Region      string `json:"region"`
	PublicIP    string `json:"public_ip"`
	Country     string `json:"country"`
	City        string `json:"city"`
	State       string `json:"state"` // state or province, e.g. "Illinois"
	Version     string `json:"version"`
	Status      string `json:"status"`
	Enabled     bool   `json:"enabled"`
	AutoSleep   bool   `json:"auto_sleep"`
	Render      bool   `json:"render"`
	AllowHeaded bool   `json:"allow_headed"`
	LastError   string `json:"last_error"`
	LastSeenAt  *int64 `json:"last_seen_at,omitempty"`
	CreatedAt   int64  `json:"created_at"`
}

const agentCols = `id, name, base_url, route_region, region, public_ip, country, city, state, version, status, enabled, auto_sleep, render, allow_headed, last_error, last_seen_at, created_at`

func scanAgent(row scanner) (*Agent, error) {
	var a Agent
	var seen sql.NullInt64
	if err := row.Scan(&a.ID, &a.Name, &a.BaseURL, &a.RouteRegion, &a.Region, &a.PublicIP, &a.Country, &a.City, &a.State, &a.Version, &a.Status,
		&a.Enabled, &a.AutoSleep, &a.Render, &a.AllowHeaded, &a.LastError, &seen, &a.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if seen.Valid {
		a.LastSeenAt = &seen.Int64
	}
	return &a, nil
}

var ErrDuplicate = errors.New("already exists")

// CreateAgent registers an agent. region may be empty (filled in by the first health ping).
func (s *Store) CreateAgent(ctx context.Context, name, baseURL, region string, autoSleep bool) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO agents(name, base_url, region, auto_sleep, status, created_at) VALUES(?, ?, ?, ?, 'unknown', ?)`,
		name, baseURL, region, autoSleep, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return res.LastInsertId()
}

// CreateRoutedAgent registers one region of a multi-region app (Fly.io): the
// same baseURL for every region, told apart by routeRegion.
func (s *Store) CreateRoutedAgent(ctx context.Context, name, baseURL, routeRegion string) (int64, error) {
	res, err := s.DB.ExecContext(ctx, `INSERT INTO agents(name, base_url, route_region, region, auto_sleep, status, created_at)
		VALUES(?, ?, ?, ?, 1, 'unknown', ?)`, name, baseURL, routeRegion, routeRegion, now())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) AgentByID(ctx context.Context, id int64) (*Agent, error) {
	return scanAgent(s.DB.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE id = ?`, id))
}

func (s *Store) AgentByURL(ctx context.Context, baseURL string) (*Agent, error) {
	return scanAgent(s.DB.QueryRowContext(ctx, `SELECT `+agentCols+` FROM agents WHERE base_url = ? AND route_region = ''`, baseURL))
}

func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+agentCols+` FROM agents ORDER BY region, name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Agent{}
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// AgentHealth is what a successful health ping or check reports.
type AgentHealth struct {
	Region, PublicIP, Country, City, State, Version string
	Render, AllowHeaded                             bool
}

// MarkAgentSeen records a successful contact.
func (s *Store) MarkAgentSeen(ctx context.Context, id int64, h *AgentHealth) error {
	if h == nil {
		_, err := s.DB.ExecContext(ctx, `UPDATE agents SET status = 'online', last_error = '', last_seen_at = ? WHERE id = ?`, now(), id)
		return err
	}
	// Serialised so two pings at once can't both see the old location and
	// log the same move twice.
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	var name, oldRegion, oldCountry, oldCity, oldState, oldIP string
	_ = s.DB.QueryRowContext(ctx, `SELECT name, region, country, city, state, public_ip FROM agents WHERE id = ?`, id).
		Scan(&name, &oldRegion, &oldCountry, &oldCity, &oldState, &oldIP)
	_, err := s.DB.ExecContext(ctx, `UPDATE agents SET status = 'online', last_error = '', last_seen_at = ?,
		region = CASE WHEN ? <> '' THEN ? ELSE region END, public_ip = ?, country = ?, city = ?, state = ?, version = ?, render = ?, allow_headed = ?
		WHERE id = ?`, now(), h.Region, h.Region, h.PublicIP, h.Country, h.City, h.State, h.Version, h.Render, h.AllowHeaded, id)
	if err != nil {
		return err
	}
	// Keep a record of when each location of a location-following agent
	// (the local one, region local-<country>, which follows the VPN) began.
	if !strings.HasPrefix(h.Region, "local-") || h.Country == "" {
		return nil
	}
	from, fromRegion, fromState := Place(oldCity, oldCountry), oldRegion, oldState
	// A state appearing where none was known (an older agent or database)
	// isn't a move.
	samePlace := h.Country == oldCountry && h.City == oldCity &&
		(h.State == oldState || h.State == "" || oldState == "")
	// A new public IP in the same place means the VPN reconnected (often to
	// another server in the same city): recorded as a reconnect.
	reconnect := samePlace && oldIP != "" && h.PublicIP != "" && h.PublicIP != oldIP
	_, checked := s.historyChecked.LoadOrStore(id, true)
	if samePlace && !reconnect {
		// Nothing changed. On the first contact since the server started, an
		// agent with no history yet gets its current place recorded as the start.
		if checked {
			return nil
		}
		var n int
		_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE action = ? AND json_extract(details_json, '$.agent_id') = ?`,
			ActionLocationChanged, id).Scan(&n)
		if n > 0 {
			return nil
		}
		from, fromRegion, fromState, oldIP = "", "", "", ""
	}
	_ = s.Audit(ctx, 0, ActionLocationChanged, map[string]any{
		"agent_id": id, "agent": name, "from": from, "from_region": fromRegion,
		"to": Place(h.City, h.Country), "region": h.Region, "ip": h.PublicIP,
		"reconnect": reconnect, "from_ip": oldIP, "state": h.State, "from_state": fromState,
	})
	return nil
}

// ActionLocationChanged is the audit action for a local agent's move or reconnect.
const ActionLocationChanged = "agent_location_changed"

// Place is the agent's location: "Chicago, Illinois, US".
func (a Agent) Place() string { return PlaceState(a.City, a.State, a.Country) }

// PlaceState is "City, State, CC" ("Chicago, Illinois, US"), leaving out a
// part that is unknown or repeats the city ("Singapore, SG").
func PlaceState(city, state, country string) string {
	if state == "" || state == city || country == "" {
		return Place(city, country)
	}
	if city == "" {
		return state + ", " + country
	}
	return city + ", " + state + ", " + country
}

// Place is "City, CC", or just the country code, or "" when unknown.
func Place(city, country string) string {
	switch {
	case country == "":
		return ""
	case city == "":
		return country
	}
	return city + ", " + country
}

// LocationChange is one recorded move of a location-following agent.
type LocationChange struct {
	ID                 int64 // its audit log entry
	At                 int64
	Agent, From, To    string
	Region, FromRegion string
	IP, FromIP         string
	State, FromState   string // state or province, when known
	Reconnect          bool   // same place, new IP (the VPN reconnected)
	Note               string // your own note, e.g. the VPN server's name
}

// ToPlace is the destination with its state: "Chicago, Illinois, US".
func (c LocationChange) ToPlace() string { return withState(c.To, c.State) }

// FromPlace is the previous location with its state.
func (c LocationChange) FromPlace() string { return withState(c.From, c.FromState) }

// withState puts a state into a recorded "City, CC" place.
func withState(place, state string) string {
	city, cc, ok := strings.Cut(place, ", ")
	if !ok || state == "" || state == city {
		return place
	}
	return city + ", " + state + ", " + cc
}

// LocationHistory returns the most recent location changes, newest first.
func (s *Store) LocationHistory(ctx context.Context, limit int) ([]LocationChange, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT a.id, a.details_json, a.created_at, COALESCE(n.note, '')
		FROM audit_log a LEFT JOIN location_notes n ON n.audit_id = a.id
		WHERE a.action = ? ORDER BY a.id DESC LIMIT ?`, ActionLocationChanged, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LocationChange
	for rows.Next() {
		var raw string
		var c LocationChange
		if err := rows.Scan(&c.ID, &raw, &c.At, &c.Note); err != nil {
			return nil, err
		}
		var d struct {
			Agent, From, To, Region, IP string
			FromRegion                  string `json:"from_region"`
			FromIP                      string `json:"from_ip"`
			FromState                   string `json:"from_state"`
			State                       string
			Reconnect                   bool
		}
		_ = json.Unmarshal([]byte(raw), &d)
		c.Agent, c.From, c.To, c.Region, c.FromRegion, c.IP = d.Agent, d.From, d.To, d.Region, d.FromRegion, d.IP
		c.FromIP, c.Reconnect, c.State, c.FromState = d.FromIP, d.Reconnect, d.State, d.FromState
		out = append(out, c)
	}
	return out, rows.Err()
}

// SetAgentStatus records a failed contact or an inferred state (sleeping).
func (s *Store) SetAgentStatus(ctx context.Context, id int64, status, lastErr string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE agents SET status = ?, last_error = ? WHERE id = ?`, status, lastErr, id)
	return err
}

func (s *Store) UpdateAgent(ctx context.Context, id int64, name string, enabled, autoSleep bool) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE agents SET name = ?, enabled = ?, auto_sleep = ? WHERE id = ?`, name, enabled, autoSleep, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteAgent(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM agents WHERE id = ?`, id)
	return err
}

// SetResultScreenshot stores the screenshot path of a result.
func (s *Store) SetResultScreenshot(ctx context.Context, id int64, path string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE check_results SET screenshot_path = ? WHERE id = ?`, path, id)
	return err
}

func (s *Store) ResultByID(ctx context.Context, id int64) (*CheckResult, error) {
	return scanResult(s.DB.QueryRowContext(ctx, `SELECT `+resultCols+` FROM check_results WHERE id = ?`, id))
}

// LatestRegionalResults returns the newest result per region and check type
// for a target, excluding the central API check.
func (s *Store) LatestRegionalResults(ctx context.Context, targetID int64) ([]CheckResult, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+resultCols+` FROM check_results c
		WHERE c.target_id = ? AND c.region <> 'central' AND c.id = (
			SELECT c2.id FROM check_results c2 WHERE c2.target_id = c.target_id AND c2.region = c.region AND c2.check_type = c.check_type
			ORDER BY c2.created_at DESC, c2.id DESC LIMIT 1)
		ORDER BY c.region, c.check_type`, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CheckResult
	for rows.Next() {
		r, err := scanResult(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// MaxLocationNote is the longest note on a VPN connection, in characters.
const MaxLocationNote = 120

// SetLocationNote saves your note on a VPN connection (its audit entry id);
// an empty note removes it. ErrNotFound if id isn't a location change.
func (s *Store) SetLocationNote(ctx context.Context, id int64, note string) error {
	note = strings.Join(strings.Fields(note), " ")
	if r := []rune(note); len(r) > MaxLocationNote {
		note = string(r[:MaxLocationNote])
	}
	var n int
	if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit_log WHERE id = ? AND action = ?`, id, ActionLocationChanged).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	if note == "" {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM location_notes WHERE audit_id = ?`, id)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO location_notes (audit_id, note, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (audit_id) DO UPDATE SET note = excluded.note, updated_at = excluded.updated_at`, id, note, now())
	return err
}
