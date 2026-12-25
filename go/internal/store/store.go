//go:build cgo

// Package store keeps the inventory (movies and episodes with what is inside their files) and a sample of the
// releases already seen by searches, in a SQLite file. Every change is written at once (WAL mode), so a power cut
// loses nothing, and nothing needs to be held in memory: lists are read page by page.
package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/arr"
	"github.com/flipou83/audiograft/internal/media"
	"github.com/flipou83/audiograft/internal/scoring"
	"github.com/flipou83/audiograft/internal/sqlite"
)

// Entry is one media file of the inventory with what was read inside it.
type Entry struct {
	arr.Item
	MTime    int64              `json:"mtime"`
	Checked  float64            `json:"checked"`
	Video    *media.Video       `json:"video,omitempty"`
	Audio    []media.AudioTrack `json:"audio,omitempty"`
	Duration float64            `json:"duration,omitempty"`
	Error    string             `json:"error,omitempty"`
	Status   string             `json:"status"` // new | analysed | error
}

// Seen is a release seen by a search, with the score Radarr/Sonarr gave it.
type Seen struct {
	ItemKey   string   `json:"item_key"`
	GUID      string   `json:"guid"`
	Title     string   `json:"title"`
	Score     int      `json:"score"`
	Size      *int64   `json:"size"`
	Languages []string `json:"languages"`
	ProfileID int      `json:"profile_id"`
	App       string   `json:"app"`
}

// Store is safe for concurrent use.
type Store struct {
	db   *sqlite.DB
	away sync.Map // app -> files that vanished all at once
}

const maxSeen = 4000

const schemaVersion = 1

const schema = `
CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS entries(
  key TEXT PRIMARY KEY,
  app TEXT NOT NULL,
  title TEXT NOT NULL,
  path TEXT NOT NULL,
  size INTEGER NOT NULL,
  profile_id INTEGER NOT NULL,
  arr_score INTEGER,
  status TEXT NOT NULL,
  lossy INTEGER NOT NULL DEFAULT 0,
  h264 INTEGER NOT NULL DEFAULT 0,
  sdr INTEGER NOT NULL DEFAULT 0,
  data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS entries_app_title ON entries(app, title);
CREATE INDEX IF NOT EXISTS entries_status ON entries(status);
CREATE TABLE IF NOT EXISTS seen(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app TEXT NOT NULL,
  profile_id INTEGER NOT NULL,
  data TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS seen_app ON seen(app, profile_id);
`

// Open opens (or creates) the database. When an old inventory.json sits next to it and the database is empty, its
// content is imported once and the old file is renamed inventory.json.imported (never deleted).
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	db, err := sqlite.Open(path)
	if err != nil {
		return nil, err
	}
	if err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	rows, err := db.Query("SELECT v FROM meta WHERE k='schema'")
	if err != nil {
		db.Close()
		return nil, err
	}
	if v, _ := strconv.Atoi(rows0(rows)); v > schemaVersion {
		db.Close()
		return nil, fmt.Errorf("the database was written by a newer Audiograft (schema %s, this one knows %d)", rows0(rows), schemaVersion)
	}
	if err := db.Exec("INSERT OR REPLACE INTO meta VALUES('schema',?)", fmt.Sprint(schemaVersion)); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	s.importLegacy(filepath.Join(filepath.Dir(path), "inventory.json"))
	return s, nil
}

func rows0(rows []sqlite.Row) string {
	if len(rows) == 0 {
		return "0"
	}
	return rows[0].Str(0)
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) importLegacy(p string) {
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	if n, _ := s.count("SELECT COUNT(*) FROM entries"); n > 0 {
		return
	}
	var old struct {
		Entries map[string]*Entry `json:"entries"`
		Seen    []Seen            `json:"seen"`
	}
	if json.Unmarshal(b, &old) != nil {
		return
	}
	err = s.db.Tx(func(tx *sqlite.Tx) error {
		for _, e := range old.Entries {
			if err := putTx(tx, *e); err != nil {
				return err
			}
		}
		for _, r := range old.Seen {
			if err := seenTx(tx, r); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		_ = os.Rename(p, p+".imported")
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// flags are the facts the library filters use, kept in their own columns so a filter is a database query.
func flags(e Entry) (lossy, h264, sdr bool) {
	if len(e.Audio) > 0 {
		lossy = true
		for _, a := range e.Audio {
			if media.Lossless[a.Cls] {
				lossy = false
			}
		}
	}
	if e.Video != nil {
		h264 = e.Video.Codec == "h264"
		sdr = e.Video.HDR == "sdr"
	}
	return
}

func putTx(tx *sqlite.Tx, e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	lo, h, sd := flags(e)
	var score any
	if e.ArrScore != nil {
		score = int64(*e.ArrScore)
	}
	return tx.Exec(`INSERT OR REPLACE INTO entries(key,app,title,path,size,profile_id,arr_score,status,lossy,h264,sdr,data)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, e.Key, e.App, e.Title, e.Path, e.Size, e.ProfileID, score, e.Status,
		b2i(lo), b2i(h), b2i(sd), string(b))
}

func seenTx(tx *sqlite.Tx, r Seen) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return tx.Exec("INSERT INTO seen(app,profile_id,data) VALUES(?,?,?)", r.App, r.ProfileID, string(b))
}

func decode(r sqlite.Row, col int) (Entry, bool) {
	var e Entry
	if json.Unmarshal([]byte(r.Str(col)), &e) != nil {
		return Entry{}, false
	}
	return e, true
}

func (s *Store) count(q string, args ...any) (int, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	return int(rows[0].Int(0)), nil
}

// Get returns one entry.
func (s *Store) Get(key string) (Entry, bool) {
	rows, err := s.db.Query("SELECT data FROM entries WHERE key=?", key)
	if err != nil || len(rows) == 0 {
		return Entry{}, false
	}
	return decode(rows[0], 0)
}

// Put adds or replaces an entry.
func (s *Store) Put(e Entry) error {
	return s.db.Tx(func(tx *sqlite.Tx) error { return putTx(tx, e) })
}

// Sync makes the entries of an app equal to the list Radarr/Sonarr gave: new files appear, vanished ones leave, and
// a file whose path or size changed is marked for a new analysis. Returns (added, removed, changed).
func (s *Store) Sync(app string, items []arr.Item) (added, removed, changed int) {
	_ = s.db.Tx(func(tx *sqlite.Tx) error {
		added, removed, changed = 0, 0, 0
		have := map[string]Entry{}
		stored := map[string]string{} // the text in the database, to leave unchanged lines alone
		rows, err := s.db.QueryLocked("SELECT data FROM entries WHERE app=?", app)
		if err != nil {
			return err
		}
		for _, r := range rows {
			if e, ok := decode(r, 0); ok {
				have[e.Key], stored[e.Key] = e, r.Str(0)
			}
		}
		seen := map[string]bool{}
		for _, it := range items {
			seen[it.Key] = true
			old, ok := have[it.Key]
			switch {
			case !ok:
				if err := putTx(tx, Entry{Item: it, Status: "new"}); err != nil {
					return err
				}
				added++
			case old.Path != it.Path || old.Size != it.Size:
				if err := putTx(tx, Entry{Item: it, Status: "new"}); err != nil {
					return err
				}
				changed++
			default:
				old.Item = it // title, score, profile may have changed
				// Most files did not change at all: writing the whole library again each time would wear the disk and
				// hold the database for nothing.
				if b, err := json.Marshal(old); err == nil && string(b) == stored[it.Key] {
					continue
				}
				if err := putTx(tx, old); err != nil {
					return err
				}
			}
		}
		var gone []string
		for k := range have {
			if !seen[k] {
				gone = append(gone, k)
			}
		}
		mark := "gone:" + app
		if len(gone) > max(20, len(have)/10) {
			// A tenth of the library at once is not a clean-up: more likely a disk that Radarr/Sonarr do not see for a
			// moment. Forgetting these files would also forget all that was measured for them. They stay for a week.
			since := time.Now().Unix()
			if rows, err := s.db.QueryLocked("SELECT v FROM meta WHERE k=?", mark); err == nil && len(rows) > 0 {
				since, _ = strconv.ParseInt(rows[0].Str(0), 10, 64)
			} else if err := tx.Exec("INSERT OR REPLACE INTO meta VALUES(?,?)", mark, fmt.Sprint(since)); err != nil {
				return err
			}
			if time.Now().Unix()-since < 7*86400 {
				s.away.Store(app, len(gone))
				return nil
			}
		}
		s.away.Delete(app)
		if err := tx.Exec("DELETE FROM meta WHERE k=?", mark); err != nil {
			return err
		}
		for _, k := range gone {
			if err := tx.Exec("DELETE FROM entries WHERE key=?", k); err != nil {
				return err
			}
			removed++
		}
		return nil
	})
	return
}

// Away is how many files of an app vanished all at once and are kept for a while (see Sync).
func (s *Store) Away(app string) int {
	n, _ := s.away.Load(app)
	v, _ := n.(int)
	return v
}

// List returns every entry of an app ("" = all), sorted by title. Fine for jobs; the web page uses Page.
func (s *Store) List(app string) []Entry {
	q, args := "SELECT data FROM entries ORDER BY title, key", []any{}
	if app != "" {
		q, args = "SELECT data FROM entries WHERE app=? ORDER BY title, key", []any{app}
	}
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil
	}
	out := make([]Entry, 0, len(rows))
	for _, r := range rows {
		if e, ok := decode(r, 0); ok {
			out = append(out, e)
		}
	}
	return out
}

// Filters the library page offers. Each is a column test, so it is cheap and cannot be injected into.
var filterSQL = map[string]string{
	"all": "1=1", "lossy": "lossy=1", "h264": "h264=1", "sdr": "sdr=1", "error": "status='error'", "new": "status='new'",
}

// PageResult is one page of the library with the counts the filter buttons show.
type PageResult struct {
	Total  int            `json:"total"`
	Counts map[string]int `json:"counts"`
	Items  []Entry        `json:"items"`
}

func likeEscape(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(q)
}

// Page returns entries of one app matching a filter and a text search, worst Radarr/Sonarr score first.
// An unknown filter name is treated as "all". limit is capped at 500.
func (s *Store) Page(app, filter, query string, offset, limit int) (PageResult, error) {
	cond, ok := filterSQL[filter]
	if !ok {
		cond = filterSQL["all"]
	}
	if limit <= 0 {
		limit = 60
	}
	if limit > 500 {
		limit = 500
	}
	if offset < 0 {
		offset = 0
	}
	like := "%" + likeEscape(strings.ToLower(query)) + "%"
	res := PageResult{Counts: map[string]int{}, Items: []Entry{}}
	// app "all" = films and series together; the "?" is then compared with itself so the query keeps the same shape
	appCond, appArg := "app=?", app
	if app == "all" {
		appCond, appArg = "(app='radarr' OR app='sonarr') AND ?=?", "all"
	}
	args := func(more ...any) []any {
		a := []any{appArg}
		if app == "all" {
			a = append(a, appArg)
		}
		return append(a, more...)
	}
	for name, c := range filterSQL {
		n, err := s.count("SELECT COUNT(*) FROM entries WHERE "+appCond+" AND "+c+" AND lower(title) LIKE ? ESCAPE '\\'", args(like)...)
		if err != nil {
			return res, err
		}
		res.Counts[name] = n
	}
	res.Total = res.Counts[filter]
	if !ok {
		res.Total = res.Counts["all"]
	}
	rows, err := s.db.Query(`SELECT data FROM entries WHERE `+appCond+` AND `+cond+` AND lower(title) LIKE ? ESCAPE '\'
		ORDER BY COALESCE(arr_score,0), title, key LIMIT ? OFFSET ?`, args(like, limit, offset)...)
	if err != nil {
		return res, err
	}
	for _, r := range rows {
		if e, ok := decode(r, 0); ok {
			res.Items = append(res.Items, e)
		}
	}
	return res, nil
}

// Counts returns the number of entries per status.
func (s *Store) Counts() (total int, byStatus map[string]int) {
	byStatus = map[string]int{}
	rows, err := s.db.Query("SELECT status, COUNT(*) FROM entries GROUP BY status")
	if err != nil {
		return
	}
	for _, r := range rows {
		byStatus[r.Str(0)] = int(r.Int(1))
		total += int(r.Int(1))
	}
	return
}

// Pending are the entries still to analyse.
func (s *Store) Pending() []Entry {
	rows, err := s.db.Query("SELECT data FROM entries WHERE status='new' ORDER BY title, key")
	if err != nil {
		return nil
	}
	var out []Entry
	for _, r := range rows {
		if e, ok := decode(r, 0); ok {
			out = append(out, e)
		}
	}
	return out
}

// ResetAnalysis puts every entry back to "new": the next scan reads each file again from zero. Returns how many.
func (s *Store) ResetAnalysis() int {
	n := 0
	for _, e := range s.List("") {
		e.Status, e.Error, e.Checked = "new", "", 0
		if s.Put(e) == nil {
			n++
		}
	}
	return n
}

// Analysed records what was read in a file (or why it could not be read).
func (s *Store) Analysed(key string, info *media.Info, mtime int64, errMsg string) {
	e, ok := s.Get(key)
	if !ok {
		return
	}
	e.MTime, e.Checked, e.Error = mtime, float64(time.Now().UnixNano())/1e9, errMsg
	if info != nil {
		e.Video, e.Audio, e.Duration, e.Status = info.Video, info.Audio, info.Duration, "analysed"
	} else {
		e.Status = "error"
	}
	_ = s.Put(e)
}

// ProfileCounts implements scoring.Counter: how many media use each quality profile.
func (s *Store) ProfileCounts() map[string]map[int]int {
	out := map[string]map[int]int{"radarr": {}, "sonarr": {}}
	rows, err := s.db.Query("SELECT app, profile_id, COUNT(*) FROM entries WHERE profile_id<>0 GROUP BY app, profile_id")
	if err != nil {
		return out
	}
	for _, r := range rows {
		if m, ok := out[r.Str(0)]; ok {
			m[int(r.Int(1))] = int(r.Int(2))
		}
	}
	return out
}

// AddSeen remembers releases seen by a search (a bounded sample: the newest are kept).
func (s *Store) AddSeen(rs []Seen) {
	_ = s.db.Tx(func(tx *sqlite.Tx) error {
		for _, r := range rs {
			if err := seenTx(tx, r); err != nil {
				return err
			}
		}
		return tx.Exec("DELETE FROM seen WHERE id <= (SELECT MAX(id) FROM seen) - ?", maxSeen)
	})
}

// SampleReleases implements scoring.Sampler: a random sample of the versions the searches of the last days have found,
// with the score Radarr/Sonarr gave to their name (older ones may have been rated with other profiles).
func (s *Store) SampleReleases(app string, limit int) []scoring.Sample {
	if rows, err := s.db.Query("SELECT r.title, r.cf_score, i.profile_id FROM releases r JOIN items i ON i.key=r.item_key WHERE i.app=? AND i.profile_id<>0 AND r.cf_score IS NOT NULL AND r.last_seen>? ORDER BY RANDOM() LIMIT ?",
		app, float64(time.Now().Unix()-3*86400), limit); err == nil && len(rows) >= scoring.CheckMin {
		out := make([]scoring.Sample, 0, len(rows))
		for _, r := range rows {
			out = append(out, scoring.Sample{Title: r.Str(0), Score: int(r.Int(1)), ProfileID: int(r.Int(2))})
		}
		return out
	}
	rows, err := s.db.Query("SELECT data FROM seen WHERE app=? AND profile_id<>0 ORDER BY RANDOM() LIMIT ?", app, limit)
	if err != nil {
		return nil
	}
	var out []scoring.Sample
	for _, row := range rows {
		var r Seen
		if json.Unmarshal([]byte(row.Str(0)), &r) == nil {
			out = append(out, scoring.Sample{Title: r.Title, Score: r.Score, Size: r.Size, Languages: r.Languages, ProfileID: r.ProfileID})
		}
	}
	return out
}

// Stats is what the dashboard draws: how many files use each video codec, and how far the analysis is.
type Stats struct {
	Codecs map[string]int `json:"codecs"`
	Status map[string]int `json:"status"`
	Total  int            `json:"total"`
}

// Stats counts the files of an app ("" = all) by codec and by status.
func (s *Store) Stats(app string) (Stats, error) {
	st := Stats{Codecs: map[string]int{}, Status: map[string]int{}}
	where, args := "", []any{}
	if app != "" {
		where, args = " WHERE app=?", []any{app}
	}
	rows, err := s.db.Query("SELECT COALESCE(json_extract(data,'$.video.codec'),'unknown'), COUNT(*) FROM entries"+where+" GROUP BY 1", args...)
	if err != nil {
		return st, err
	}
	for _, r := range rows {
		st.Codecs[r.Str(0)] = int(r.Int(1))
		st.Total += int(r.Int(1))
	}
	rows, err = s.db.Query("SELECT status, COUNT(*) FROM entries"+where+" GROUP BY 1", args...)
	if err != nil {
		return st, err
	}
	for _, r := range rows {
		st.Status[r.Str(0)] = int(r.Int(1))
	}
	return st, nil
}

// Backup writes a consistent copy of the whole database (inventory, engine tables, history) to dest. VACUUM INTO is
// safe while the program runs: readers and writers are not blocked for long.
func (s *Store) Backup(dest string) error {
	_ = os.Remove(dest)
	return s.db.Exec("VACUUM INTO ?", dest)
}
