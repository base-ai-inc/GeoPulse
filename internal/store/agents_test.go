package store

import (
	"context"
	"testing"

	"geopulse/internal/migrations"
)

// Migration 0005 rebuilds the agents table. With foreign keys left on, the
// DROP TABLE would set every result's agent_id to NULL; check it doesn't.
func TestAgentRoutesMigrationKeepsReferences(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	agentID, err := s.CreateAgent(ctx, "Local", "http://127.0.0.1:8081", "local", false)
	if err != nil {
		t.Fatal(err)
	}
	targetID, _, err := s.UpsertTarget(ctx, Target{Platform: "youtube", Kind: "video", ExternalID: "AAAAAAAAAA1", DisplayName: "v"})
	if err != nil {
		t.Fatal(err)
	}
	resID, err := s.InsertResult(ctx, CheckResult{TargetID: targetID, AgentID: &agentID, Region: "local", CheckType: "reachability", Status: "ok", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Run 0005 again over the populated database (and the later migrations
	// that add agent columns, which its rebuild drops).
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM schema_migrations WHERE version IN ('0005_agent_routes.sql', '0007_agent_state.sql')`); err != nil {
		t.Fatal(err)
	}
	if err := migrations.Apply(ctx, s.DB); err != nil {
		t.Fatal(err)
	}
	var got *int64
	if err := s.DB.QueryRowContext(ctx, `SELECT agent_id FROM check_results WHERE id = ?`, resID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got == nil || *got != agentID {
		t.Fatalf("result lost its agent: %v", got)
	}
	var fk int
	if err := s.DB.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Errorf("foreign keys not back on: %d %v", fk, err)
	}
	a, err := s.AgentByID(ctx, agentID)
	if err != nil || a.Name != "Local" || a.RouteRegion != "" {
		t.Fatalf("agent after rebuild: %+v %v", a, err)
	}
}

func TestRoutedAgentsShareAURL(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	const base = "https://geopulse-agents.fly.dev"
	for _, r := range []string{"lhr", "syd"} {
		if _, err := s.CreateRoutedAgent(ctx, "Fly "+r, base, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.CreateRoutedAgent(ctx, "again", base, "lhr"); err != ErrDuplicate {
		t.Errorf("duplicate region: %v", err)
	}
	// A plain agent on the same URL is a different row; AgentByURL finds only it.
	if _, err := s.AgentByURL(ctx, base); err != ErrNotFound {
		t.Errorf("AgentByURL should ignore routed agents: %v", err)
	}
	list, _ := s.ListAgents(ctx)
	if len(list) != 2 || list[0].Region != "lhr" || list[0].RouteRegion != "lhr" || !list[0].AutoSleep {
		t.Errorf("routed agents: %+v", list)
	}
}
