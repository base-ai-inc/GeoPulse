package store

import (
	"context"
	"database/sql"
)

// RegionStatus is the newest result for one target, region and check type.
type RegionStatus struct {
	TargetID  int64
	Region    string
	CheckType string
	Status    string
	CreatedAt int64
}

// LatestByRegion returns the newest result per (target, region, check type),
// for the dashboard's per-region status columns. Results older than sinceUnix
// are ignored, so a region that stopped being checked drops off the grid.
func (s *Store) LatestByRegion(ctx context.Context, sinceUnix int64) ([]RegionStatus, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT target_id, region, check_type, status, created_at FROM (
		SELECT target_id, region, check_type, status, created_at,
			ROW_NUMBER() OVER (PARTITION BY target_id, region, check_type ORDER BY created_at DESC, id DESC) AS rn
		FROM check_results WHERE created_at >= ?) WHERE rn = 1`, sinceUnix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RegionStatus{}
	for rows.Next() {
		var r RegionStatus
		if err := rows.Scan(&r.TargetID, &r.Region, &r.CheckType, &r.Status, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ResultPoint is one check result reduced to what the dashboard charts need.
type ResultPoint struct {
	Region    string
	Status    string
	LatencyMS *int
	CreatedAt int64
}

// MaxChartPoints caps how many results the charts read, newest first.
const MaxChartPoints = 200000

// ResultPoints returns results since sinceUnix (oldest first) for the charts.
func (s *Store) ResultPoints(ctx context.Context, sinceUnix int64) ([]ResultPoint, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT region, status, latency_ms, created_at FROM (
		SELECT region, status, latency_ms, created_at, id FROM check_results
		WHERE created_at >= ? ORDER BY created_at DESC, id DESC LIMIT ?) ORDER BY created_at, id`, sinceUnix, MaxChartPoints)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ResultPoint{}
	for rows.Next() {
		var p ResultPoint
		var lat sql.NullInt64
		if err := rows.Scan(&p.Region, &p.Status, &lat, &p.CreatedAt); err != nil {
			return nil, err
		}
		if lat.Valid {
			v := int(lat.Int64)
			p.LatencyMS = &v
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
