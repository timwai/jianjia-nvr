package platform

import (
	"os"
	"time"
)

// Persist completion before releasing the unique staging copy. A leftover
// pending manifest can safely be replayed after a crash at either deletion.
func (s *Server) finishIngest(j *Job, p pendingSegment) error {
	j.State = "completed"
	j.Progress = 100
	j.Error = ""
	j.Updated = time.Now().UTC()
	if e := s.store.put("jobs", j.ID, *j); e != nil {
		return e
	}
	_ = os.Remove(p.Filename)
	_ = os.Remove(j.Source)
	var failed int
	e := s.store.db.QueryRow("SELECT COUNT(*) FROM records WHERE kind='jobs' AND json_extract(data,'$.kind')='ingest' AND json_extract(data,'$.target')=? AND json_extract(data,'$.state') IN ('queued','running','failed','interrupted')", p.LibraryID).Scan(&failed)
	if e == nil && failed == 0 {
		s.resolve("upload", p.LibraryID)
	}
	return nil
}
