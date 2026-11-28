package platform

import (
	"errors"
	"sort"
	"time"
)

type clipSpan struct {
	Segment    Segment
	Start, End time.Time
}

func exportSpans(segments []Segment, start, end time.Time) ([]clipSpan, error) {
	sort.SliceStable(segments, func(i, j int) bool { return segments[i].Start.Before(segments[j].Start) })
	spans := make([]clipSpan, 0, len(segments))
	cursor := start
	// JavaScript dates retain milliseconds; tolerate only that rounding error.
	const rounding = time.Millisecond
	for _, seg := range segments {
		a, z := seg.Start, seg.End
		if a.Before(cursor) {
			a = cursor
		}
		if z.After(end) {
			z = end
		}
		if !z.After(a) {
			continue
		}
		if a.Sub(cursor) > rounding {
			return nil, errors.New("录像未完整覆盖所选范围，请避开录像缺口")
		}
		spans = append(spans, clipSpan{Segment: seg, Start: a, End: z})
		cursor = z
		if !cursor.Before(end) {
			break
		}
	}
	if len(spans) == 0 || end.Sub(cursor) > rounding {
		return nil, errors.New("录像未完整覆盖所选范围，请缩小导出范围")
	}
	return spans, nil
}
