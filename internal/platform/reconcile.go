package platform

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// A durable session clock allows closed segments to be recovered even if the
// process dies between FFmpeg updating its CSV and the index transaction.
func (s *Server) recoverSessions() {
	_ = filepath.WalkDir(filepath.Join(s.cfg.DataDir, "stage"), func(name string, d os.DirEntry, e error) error {
		if e != nil || d.IsDir() || d.Name() != "session.json" {
			return nil
		}
		b, e := os.ReadFile(name)
		if e != nil {
			return nil
		}
		var session recordingSession
		if json.Unmarshal(b, &session) != nil || validateID(session.ChannelID) != nil || validateID(session.LibraryID) != nil || session.Anchor.IsZero() {
			return nil
		}
		dir := filepath.Dir(name)
		list, e := os.Open(filepath.Join(dir, "segments.csv"))
		if e != nil {
			return nil
		}
		defer list.Close()
		reader := csv.NewReader(list)
		for {
			row, e := reader.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				break
			}
			if len(row) != 3 {
				continue
			}
			filename := row[0]
			if !filepath.IsAbs(filename) {
				filename = filepath.Join(dir, filename)
			}
			if filepath.Dir(filename) != dir {
				continue
			}
			if _, e = os.Stat(filename); e != nil {
				continue
			}
			if _, e = os.Stat(filename + ".pending.json"); e == nil {
				continue
			}
			a, e1 := strconv.ParseFloat(row[1], 64)
			z, e2 := strconv.ParseFloat(row[2], 64)
			if e1 != nil || e2 != nil || z <= a {
				continue
			}
			info, e := s.probe(context.Background(), filename)
			if e != nil {
				continue
			}
			seg := Segment{ID: stable(filepath.Base(dir) + ":" + filepath.Base(filename)), ChannelID: session.ChannelID, Start: session.Anchor.Add(time.Duration(a * float64(time.Second))), End: session.Anchor.Add(time.Duration(z * float64(time.Second)))}
			for _, v := range info.Streams {
				if v.CodecType == "video" {
					seg.Codec = v.CodecName
					seg.Width = v.Width
					seg.Height = v.Height
				}
			}
			if seg.Codec == "" {
				continue
			}
			p := pendingSegment{Segment: seg, LibraryID: session.LibraryID, Key: "recordings/" + session.ChannelID + "/" + seg.Start.Format("2006/01/02") + "/" + seg.ID + ".mkv", Filename: filename}
			_ = atomicJSON(filename+".pending.json", p)
		}
		return nil
	})
}
