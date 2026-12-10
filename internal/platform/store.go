package platform

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "modernc.org/sqlite"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type Library struct {
	Share           string `json:"share,omitempty"`
	Domain          string `json:"domain,omitempty"`
	ID              string `json:"id"`
	Name            string `json:"name"`
	Type            string `json:"type"`
	Path            string `json:"path,omitempty"`
	Endpoint        string `json:"endpoint,omitempty"`
	Bucket          string `json:"bucket,omitempty"`
	Region          string `json:"region,omitempty"`
	Prefix          string `json:"prefix,omitempty"`
	CredentialRef   string `json:"credential_ref,omitempty"`
	Username        string `json:"username,omitempty"`
	AccessKey       string `json:"access_key,omitempty"`
	HasSessionToken bool   `json:"has_session_token,omitempty"`
	WebDAVWriteMode string `json:"webdav_write_mode,omitempty"`
	PathStyle       bool   `json:"path_style"`
	Writable        bool   `json:"writable"`
	RetentionDays   int    `json:"retention_days"`
	QuotaBytes      int64  `json:"quota_bytes"`
	UsedBytes       int64  `json:"used_bytes"`
	State           string `json:"state"`
	Identity        string `json:"identity,omitempty"`
}
type Channel struct {
	ID           string            `json:"id"`
	DeviceID     string            `json:"device_id"`
	Name         string            `json:"name"`
	Model        string            `json:"model"`
	Lens         int               `json:"lens"`
	Stream       string            `json:"stream"`
	Transport    string            `json:"transport"`
	Alternatives []string          `json:"alternatives"`
	Sources      []SourceConfig    `json:"sources,omitempty"`
	Routes       map[string]string `json:"routes,omitempty"`
}

// Declarative routing only: account tokens and passwords stay outside backups.
type SourceConfig struct {
	Name       string `json:"name"`
	AccountRef string `json:"account_ref"`
	Region     string `json:"region"`
	Host       string `json:"host"`
	DID        string `json:"did"`
	Model      string `json:"model"`
	Transport  string `json:"transport,omitempty"`
	Channel    string `json:"channel,omitempty"`
	Quality    string `json:"quality,omitempty"`
}
type Policy struct {
	ID        string `json:"id"`
	LibraryID string `json:"library_id"`
	Stream    string `json:"stream"`
	Enabled   bool   `json:"enabled"`
}
type Segment struct {
	ID        string     `json:"id"`
	ChannelID string     `json:"channel_id"`
	Start     time.Time  `json:"start"`
	End       time.Time  `json:"end"`
	Codec     string     `json:"codec"`
	Width     int        `json:"width"`
	Height    int        `json:"height"`
	Locations []Location `json:"locations"`
}
type Location struct {
	ID        string `json:"id"`
	SegmentID string `json:"segment_id"`
	LibraryID string `json:"library_id"`
	Key       string `json:"key"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	State     string `json:"state"`
}
type Health struct {
	Stream       string    `json:"stream,omitempty"`
	ID           string    `json:"id"`
	State        string    `json:"state"`
	LastMedia    time.Time `json:"last_media"`
	LastSegment  time.Time `json:"last_segment"`
	LastDecode   time.Time `json:"last_decode"`
	DecodeResult string    `json:"decode_result"`
	CheckedAt    time.Time `json:"checked_at"`
	SessionStart time.Time `json:"session_start"`
	Reason       string    `json:"reason"`
}
type Alert struct {
	ID            string     `json:"id"`
	Rule          string     `json:"rule"`
	Scope         string     `json:"scope"`
	Message       string     `json:"message"`
	Severity      string     `json:"severity"`
	Count         int        `json:"count"`
	State         string     `json:"state"`
	First         time.Time  `json:"first"`
	Last          time.Time  `json:"last"`
	RecoveredAt   *time.Time `json:"recovered_at,omitempty"`
	Acknowledged  bool       `json:"acknowledged"`
	SilencedUntil *time.Time `json:"silenced_until,omitempty"`
}
type Job struct {
	Owner          string    `json:"owner,omitempty"`
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	PlaybackMode   string    `json:"playback_mode,omitempty"`
	PlaybackFormat string    `json:"playback_format,omitempty"`
	Ready          bool      `json:"ready,omitempty"`
	State          string    `json:"state"`
	ChannelID      string    `json:"channel_id,omitempty"`
	Source         string    `json:"source,omitempty"`
	Target         string    `json:"target,omitempty"`
	Start          time.Time `json:"start,omitempty"`
	End            time.Time `json:"end,omitempty"`
	Created        time.Time `json:"created"`
	Updated        time.Time `json:"updated"`
	Progress       int       `json:"progress"`
	Attempt        int       `json:"attempt"`
	Error          string    `json:"error,omitempty"`
	Artifact       string    `json:"artifact,omitempty"`
}
type Settings struct {
	ID                    string `json:"id"`
	DefaultLibrary        string `json:"default_library"`
	QuietStart            string `json:"quiet_start"`
	QuietEnd              string `json:"quiet_end"`
	Timezone              string `json:"timezone"`
	RecoveryNotifications bool   `json:"recovery_notifications"`
}
type Bookmark struct {
	ID        string    `json:"id"`
	ChannelID string    `json:"channel_id"`
	Title     string    `json:"title"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
}
type Store struct {
	db *sql.DB
	mu sync.Mutex
}

const indexTimeFormat = "2006-01-02T15:04:05.000000000Z"

func openStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, "platform.db")
	db, err := sql.Open("sqlite", name)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		"PRAGMA journal_mode=WAL", "PRAGMA busy_timeout=5000", "PRAGMA foreign_keys=ON",
		"CREATE TABLE IF NOT EXISTS metadata(version INTEGER NOT NULL)",
		"INSERT INTO metadata SELECT 1 WHERE NOT EXISTS(SELECT 1 FROM metadata)",
		"CREATE TABLE IF NOT EXISTS records(kind TEXT NOT NULL,id TEXT NOT NULL,data BLOB NOT NULL,PRIMARY KEY(kind,id))",
		"CREATE TABLE IF NOT EXISTS segments(id TEXT PRIMARY KEY,channel TEXT NOT NULL,start TEXT NOT NULL,end TEXT NOT NULL,data BLOB NOT NULL)",
		"CREATE INDEX IF NOT EXISTS segments_time ON segments(channel,start,end)",
		"CREATE INDEX IF NOT EXISTS segments_scan ON segments(start,id)",
		"CREATE INDEX IF NOT EXISTS segments_channel_scan ON segments(channel,start,id)",
		"CREATE TABLE IF NOT EXISTS locations(id TEXT PRIMARY KEY,segment TEXT NOT NULL REFERENCES segments(id),library TEXT NOT NULL,key TEXT NOT NULL,data BLOB NOT NULL,UNIQUE(library,key))",
		"CREATE INDEX IF NOT EXISTS locations_segment ON locations(segment)",
		"CREATE INDEX IF NOT EXISTS locations_library ON locations(library,segment)",
	} {
		if _, err = db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	_ = os.Chmod(name, 0600)
	return &Store{db: db}, nil
}
func (s *Store) put(kind, id string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO records(kind,id,data) VALUES(?,?,?) ON CONFLICT(kind,id) DO UPDATE SET data=excluded.data", kind, id, b)
	return err
}
func (s *Store) get(kind, id string, v any) error {
	var b []byte
	if err := s.db.QueryRow("SELECT data FROM records WHERE kind=? AND id=?", kind, id).Scan(&b); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
func readAll[T any](s *Store, kind string) ([]T, error) {
	rows, err := s.db.Query("SELECT data FROM records WHERE kind=? ORDER BY id", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		var v T
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Store) saveSegment(seg Segment, loc Location) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing []byte
	if e := tx.QueryRow("SELECT data FROM segments WHERE id=?", seg.ID).Scan(&existing); e == nil {
		var old Segment
		if json.Unmarshal(existing, &old) != nil || old.ChannelID != seg.ChannelID || !old.Start.Equal(seg.Start) || !old.End.Equal(seg.End) {
			return errors.New("录像分片标识冲突")
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if e := tx.QueryRow("SELECT data FROM locations WHERE library=? AND key=?", loc.LibraryID, loc.Key).Scan(&existing); e == nil {
		var old Location
		if json.Unmarshal(existing, &old) != nil || old.ID != loc.ID || old.SegmentID != seg.ID || old.SHA256 != loc.SHA256 {
			return errors.New("录像副本标识冲突")
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	seg.Locations = nil
	b, _ := json.Marshal(seg)
	if _, err = tx.Exec("INSERT INTO segments(id,channel,start,end,data) VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING", seg.ID, seg.ChannelID, seg.Start.UTC().Format(indexTimeFormat), seg.End.UTC().Format(indexTimeFormat), b); err != nil {
		return err
	}
	b, _ = json.Marshal(loc)
	if _, err = tx.Exec("INSERT INTO locations(id,segment,library,key,data) VALUES(?,?,?,?,?) ON CONFLICT(library,key) DO UPDATE SET data=excluded.data", loc.ID, seg.ID, loc.LibraryID, loc.Key, b); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) segments(channel, library string, from, to time.Time) ([]Segment, error) {
	out := make([]Segment, 0)
	e := s.walkSegments(context.Background(), channel, library, from, to, func(seg Segment) error {
		out = append(out, seg)
		if len(out) >= 10000 {
			return stopScan
		}
		return nil
	})
	return out, e
}
func (s *Store) location(id string) (Segment, Location, error) {
	var loc Location
	var seg Segment
	var b []byte
	if err := s.db.QueryRow("SELECT data FROM locations WHERE id=?", id).Scan(&b); err != nil {
		return seg, loc, err
	}
	if err := json.Unmarshal(b, &loc); err != nil {
		return seg, loc, err
	}
	if err := s.db.QueryRow("SELECT data FROM segments WHERE id=?", loc.SegmentID).Scan(&b); err != nil {
		return seg, loc, err
	}
	err := json.Unmarshal(b, &seg)
	return seg, loc, err
}
func uid() string            { var b [12]byte; _, _ = rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func stable(v string) string { h := sha256.Sum256([]byte(v)); return hex.EncodeToString(h[:8]) }
func atomicJSON(name string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".writing-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, name)
}
func (s *Store) snapshot(ctx context.Context, name string) error {
	_, err := s.db.ExecContext(ctx, "VACUUM INTO ?", name)
	return err
}
func validateID(id string) error {
	if len(id) < 1 || len(id) > 100 {
		return errors.New("无效的资源标识")
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return fmt.Errorf("无效的资源标识")
		}
	}
	return nil
}
