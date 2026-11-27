package platform

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var stopScan = errors.New("scan complete")

func segmentFilter(channel, library string, from, to time.Time) (string, []any) {
	q := " WHERE 1=1"
	args := []any{}
	if channel != "" {
		q += " AND channel=?"
		args = append(args, channel)
	}
	if library != "" {
		q += " AND EXISTS (SELECT 1 FROM locations WHERE locations.segment=segments.id AND library=?)"
		args = append(args, library)
	}
	if !from.IsZero() {
		q += " AND end>?"
		args = append(args, from.UTC().Format(indexTimeFormat))
	}
	if !to.IsZero() {
		q += " AND start<?"
		args = append(args, to.UTC().Format(indexTimeFormat))
	}
	return q, args
}
func (s *Store) segmentCount(channel, library string, from, to time.Time) (int, error) {
	q, args := segmentFilter(channel, library, from, to)
	var n int
	e := s.db.QueryRow("SELECT COUNT(*) FROM segments"+q, args...).Scan(&n)
	return n, e
}

// Close each page before calling the visitor: visitors may start transactions,
// and the SQLite pool deliberately has a single connection.
func (s *Store) walkSegments(ctx context.Context, channel, library string, from, to time.Time, visit func(Segment) error) error {
	filter, args := segmentFilter(channel, library, from, to)
	lastStart, lastID := "", ""
	for {
		q := "SELECT id,start,data FROM segments" + filter
		params := append([]any{}, args...)
		if lastStart != "" {
			q += " AND (start,id)>(?,?)"
			params = append(params, lastStart, lastID)
		}
		rows, e := s.db.QueryContext(ctx, q+" ORDER BY start,id LIMIT 100", params...)
		if e != nil {
			return e
		}
		page := make([]Segment, 0, 100)
		for rows.Next() {
			var raw []byte
			var seg Segment
			if e = rows.Scan(&lastID, &lastStart, &raw); e != nil {
				break
			}
			if e = json.Unmarshal(raw, &seg); e != nil {
				break
			}
			page = append(page, seg)
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil {
			return e
		}
		if len(page) == 0 {
			return nil
		}
		ids := make([]any, 0, len(page)+1)
		for _, seg := range page {
			ids = append(ids, seg.ID)
		}
		query := "SELECT data FROM locations WHERE segment IN (" + strings.TrimSuffix(strings.Repeat("?,", len(page)), ",") + ")"
		if library != "" {
			query += " AND library=?"
			ids = append(ids, library)
		}
		rows, e = s.db.QueryContext(ctx, query, ids...)
		if e != nil {
			return e
		}
		copies := map[string][]Location{}
		for rows.Next() {
			var raw []byte
			var loc Location
			if e = rows.Scan(&raw); e != nil {
				break
			}
			if e = json.Unmarshal(raw, &loc); e != nil {
				break
			}
			copies[loc.SegmentID] = append(copies[loc.SegmentID], loc)
		}
		if e == nil {
			e = rows.Err()
		}
		rows.Close()
		if e != nil {
			return e
		}
		for _, seg := range page {
			seg.Locations = copies[seg.ID]
			if len(seg.Locations) > 0 {
				if e = visit(seg); e != nil {
					if errors.Is(e, stopScan) {
						return nil
					}
					return e
				}
			}
		}
		if len(page) < 100 {
			return nil
		}
	}
}
