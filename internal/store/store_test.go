package store

import (
	"context"
	"path/filepath"
	"testing"

	"geopulse/internal/crypto"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestMigrationsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m.db")
	for i := 0; i < 2; i++ {
		s, err := Open(context.Background(), path)
		if err != nil {
			t.Fatalf("open #%d: %v", i, err)
		}
		s.Close()
	}
}

func TestUsersAndSessions(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	id, err := s.CreateUser(ctx, "Admin", "hash", RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	u, err := s.UserByUsername(ctx, "admin") // case-insensitive
	if err != nil || u.ID != id {
		t.Fatalf("lookup: %v %+v", err, u)
	}
	if _, err := s.CreateUser(ctx, "ADMIN", "h", RoleAdmin); err == nil {
		t.Fatal("expected unique violation")
	}
	sess := Session{IDHash: "h1", UserID: id, CSRF: "c", CreatedAt: 1, LastSeenAt: 1, ExpiresAt: now() + 60}
	if err := s.CreateSession(ctx, sess, "127.0.0.1", "ua"); err != nil {
		t.Fatal(err)
	}
	got, err := s.SessionByHash(ctx, "h1")
	if err != nil || got.Role != RoleAdmin || got.Username != "Admin" {
		t.Fatalf("session: %v %+v", err, got)
	}
	if err := s.DeleteUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SessionByHash(ctx, "h1"); err != ErrNotFound {
		t.Fatalf("expected cascade delete, got %v", err)
	}
}

func TestSettingsAndCanary(t *testing.T) {
	ctx := context.Background()
	s := openTest(t)
	k1, _ := crypto.GenerateKey()
	key1, _ := crypto.ParseKey(k1)
	box1, _ := crypto.NewBox(key1)
	if err := s.VerifyMasterKey(ctx, box1); err != nil {
		t.Fatal(err)
	}
	if err := s.VerifyMasterKey(ctx, box1); err != nil {
		t.Fatalf("second verify: %v", err)
	}
	k2, _ := crypto.GenerateKey()
	key2, _ := crypto.ParseKey(k2)
	box2, _ := crypto.NewBox(key2)
	if err := s.VerifyMasterKey(ctx, box2); err == nil {
		t.Fatal("expected wrong-key failure")
	}
}

func TestLatestByRegionAndResultPoints(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	id, _, err := s.UpsertTarget(ctx, Target{Platform: "youtube", Kind: "video", ExternalID: "abcdefghijk", URL: "https://youtu.be/abcdefghijk", DisplayName: "v", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	lat := 42
	for _, r := range []CheckResult{
		{TargetID: id, Region: "lhr", CheckType: "reachability", Status: "fail", CreatedAt: 1000},
		{TargetID: id, Region: "lhr", CheckType: "reachability", Status: "ok", LatencyMS: &lat, CreatedAt: 2000},
		{TargetID: id, Region: "lhr", CheckType: "render", Status: "warn", CreatedAt: 1500},
		{TargetID: id, Region: "iad", CheckType: "reachability", Status: "ok", CreatedAt: 500},
	} {
		if _, err := s.InsertResult(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LatestByRegion(ctx, 900)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"lhr/reachability": "ok", "lhr/render": "warn"}
	if len(got) != len(want) {
		t.Fatalf("LatestByRegion = %+v", got)
	}
	for _, r := range got {
		if want[r.Region+"/"+r.CheckType] != r.Status {
			t.Errorf("%s/%s = %s", r.Region, r.CheckType, r.Status)
		}
	}
	pts, err := s.ResultPoints(ctx, 900)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 3 || pts[0].CreatedAt != 1000 || pts[2].LatencyMS == nil || *pts[2].LatencyMS != 42 {
		t.Errorf("ResultPoints = %+v", pts)
	}
}
