package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocationHistory(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "t.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	local, _ := st.CreateAgent(ctx, "Local agent", "http://127.0.0.1:8081", "local", false)
	fly, _ := st.CreateAgent(ctx, "Fly lhr", "https://x.fly.dev", "lhr", true)

	seen := func(id int64, region, country, city, ip string) {
		t.Helper()
		if err := st.MarkAgentSeen(ctx, id, &AgentHealth{Region: region, Country: country, City: city, PublicIP: ip}); err != nil {
			t.Fatal(err)
		}
	}
	seen(local, "local-gb", "GB", "London", "203.0.113.1") // first location
	seen(local, "local-gb", "GB", "London", "203.0.113.1") // same: nothing new
	seen(local, "local-us", "US", "Denver", "203.0.113.2") // VPN switched
	seen(local, "local-us", "US", "Denver", "203.0.113.3") // new IP, same place: a reconnect
	seen(local, "local-us", "US", "Denver", "")            // no IP in the answer: nothing new
	seen(local, "local-us", "US", "Denver", "203.0.113.3") // same again
	seen(local, "local-us", "US", "Chicago", "203.0.113.4")
	seen(fly, "lhr", "GB", "London", "198.51.100.1") // fixed agents aren't tracked
	_ = st.MarkAgentSeen(ctx, local, nil)            // a check without location data

	h, err := st.LocationHistory(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		from, to, region string
		reconnect        bool
	}{
		{"Denver, US", "Chicago, US", "local-us", false},
		{"Denver, US", "Denver, US", "local-us", true},
		{"London, GB", "Denver, US", "local-us", false},
		{"", "London, GB", "local-gb", false},
	}
	if len(h) != len(want) {
		t.Fatalf("history = %+v", h)
	}
	for i, w := range want {
		if h[i].From != w.from || h[i].To != w.to || h[i].Region != w.region || h[i].Agent != "Local agent" || h[i].Reconnect != w.reconnect {
			t.Errorf("entry %d = %+v, want %+v", i, h[i], w)
		}
	}
	if h[1].IP != "203.0.113.3" || h[1].FromIP != "203.0.113.2" {
		t.Errorf("reconnect = %+v", h[1])
	}
	if h[2].IP != "203.0.113.2" || h[2].FromRegion != "local-gb" || h[2].FromIP != "203.0.113.1" {
		t.Errorf("entry 2 = %+v", h[2])
	}
	if h[3].FromIP != "" {
		t.Errorf("start entry has a previous IP: %+v", h[3])
	}

	// A restart with an agent that has a location but no history yet (it was
	// set before history existed): its current place becomes the start.
	_, _ = st.DB.ExecContext(ctx, `DELETE FROM audit_log`)
	st.Close()
	st2, err := Open(ctx, filepath.Join(filepath.Dir(dbPath), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	for i := 0; i < 2; i++ {
		_ = st2.MarkAgentSeen(ctx, local, &AgentHealth{Region: "local-us", Country: "US", City: "Chicago"})
	}
	h, _ = st2.LocationHistory(ctx, 10)
	if len(h) != 1 || h[0].From != "" || h[0].To != "Chicago, US" {
		t.Fatalf("after restart: %+v", h)
	}
}

func TestLocationState(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, _ := st.CreateAgent(ctx, "Local agent", "http://127.0.0.1:8081", "local", false)
	seen := func(city, state, ip string) {
		t.Helper()
		if err := st.MarkAgentSeen(ctx, id, &AgentHealth{Region: "local-us", Country: "US", City: city, State: state, PublicIP: ip}); err != nil {
			t.Fatal(err)
		}
	}
	seen("Chicago", "", "203.0.113.1")         // from before states were known
	seen("Chicago", "Illinois", "203.0.113.1") // the state appears: not a move
	seen("Detroit", "Michigan", "203.0.113.2")
	h, _ := st.LocationHistory(ctx, 10)
	if len(h) != 2 {
		t.Fatalf("history = %+v", h)
	}
	if h[0].ToPlace() != "Detroit, Michigan, US" || h[0].FromPlace() != "Chicago, Illinois, US" || h[0].To != "Detroit, US" {
		t.Errorf("move = %+v (to %q, from %q)", h[0], h[0].ToPlace(), h[0].FromPlace())
	}
	if h[1].ToPlace() != "Chicago, US" {
		t.Errorf("start = %q", h[1].ToPlace())
	}
	a, _ := st.AgentByID(ctx, id)
	if a.State != "Michigan" || a.Place() != "Detroit, Michigan, US" {
		t.Errorf("agent = %+v", a)
	}
	for in, want := range map[[3]string]string{
		{"Chicago", "Illinois", "US"}:    "Chicago, Illinois, US",
		{"Singapore", "Singapore", "SG"}: "Singapore, SG",
		{"", "Illinois", "US"}:           "Illinois, US",
		{"London", "", "GB"}:             "London, GB",
		{"", "", ""}:                     "",
	} {
		if got := PlaceState(in[0], in[1], in[2]); got != want {
			t.Errorf("PlaceState%v = %q, want %q", in, got, want)
		}
	}
}

func TestLocationNotes(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, _ := st.CreateAgent(ctx, "Local agent", "http://127.0.0.1:8081", "local", false)
	_ = st.MarkAgentSeen(ctx, id, &AgentHealth{Region: "local-us", Country: "US", City: "Chicago", PublicIP: "203.0.113.1"})
	h, _ := st.LocationHistory(ctx, 10)
	if len(h) != 1 || h[0].ID == 0 || h[0].Note != "" {
		t.Fatalf("history = %+v", h)
	}
	conn := h[0].ID

	if err := st.SetLocationNote(ctx, conn, "  Proton   US-MI#7 "); err != nil {
		t.Fatal(err)
	}
	h, _ = st.LocationHistory(ctx, 10)
	if h[0].Note != "Proton US-MI#7" {
		t.Errorf("note = %q", h[0].Note)
	}
	_ = st.SetLocationNote(ctx, conn, strings.Repeat("é", 200)) // replaced, and cut to the limit
	h, _ = st.LocationHistory(ctx, 10)
	if n := len([]rune(h[0].Note)); n != MaxLocationNote {
		t.Errorf("long note kept %d characters", n)
	}

	// Only location changes take notes.
	_ = st.Audit(ctx, 0, "wall_saved", nil)
	var other int64
	_ = st.DB.QueryRowContext(ctx, `SELECT id FROM audit_log WHERE action = 'wall_saved'`).Scan(&other)
	if err := st.SetLocationNote(ctx, other, "x"); err != ErrNotFound {
		t.Errorf("note on another entry: %v", err)
	}

	// Empty removes it; deleting the entry (retention) removes its note.
	_ = st.SetLocationNote(ctx, conn, " ")
	if h, _ = st.LocationHistory(ctx, 10); h[0].Note != "" {
		t.Errorf("not removed: %q", h[0].Note)
	}
	_ = st.SetLocationNote(ctx, conn, "again")
	if _, err := st.DB.ExecContext(ctx, `DELETE FROM audit_log WHERE id = ?`, conn); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = st.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM location_notes`).Scan(&n)
	if n != 0 {
		t.Errorf("%d notes left after their entry was deleted", n)
	}
}
