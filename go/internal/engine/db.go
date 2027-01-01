//go:build cgo

// Package engine is the working part of Audiograft: it looks for better versions of a file, downloads them, checks that
// the sound lines up, builds the new file, verifies it, swaps it in and tells Radarr/Sonarr. It is the Go port of
// db.py, context.py, search.py, downloads.py, process.py, finalize.py, sync.py, janitor.py, worker.py and fixes.py.
package engine

import (
	"encoding/json"
	"github.com/flipou83/audiograft/internal/clients"
	"log"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flipou83/audiograft/internal/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS items(
  key TEXT PRIMARY KEY, app TEXT, arr_id INTEGER, search_id INTEGER, title TEXT, path TEXT,
  size INTEGER, mtime REAL, status TEXT DEFAULT 'new', step TEXT, progress REAL DEFAULT 0, note TEXT,
  plan TEXT, checked REAL DEFAULT 0, updated REAL DEFAULT 0, orig_lang TEXT, profile_id INTEGER,
  season INTEGER, episode INTEGER, current TEXT, wanted TEXT, series_id INTEGER,
  last_names REAL DEFAULT 0, last_detail REAL DEFAULT 0, last_modified REAL DEFAULT 0, available TEXT,
  fail_count INTEGER DEFAULT 0, arr_score INTEGER, decision TEXT);
CREATE TABLE IF NOT EXISTS releases(
  item_key TEXT, guid TEXT, title TEXT, indexer TEXT, protocol TEXT, size INTEGER, seeders INTEGER,
  cf_score INTEGER, info TEXT, probed INTEGER DEFAULT 0, status TEXT DEFAULT 'seen',
  first_seen REAL, last_seen REAL, raw TEXT, PRIMARY KEY(item_key, guid));
CREATE TABLE IF NOT EXISTS attempts(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, guid TEXT, title TEXT, result TEXT, reason TEXT, ts REAL);
CREATE TABLE IF NOT EXISTS syncs(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, title TEXT, ok INTEGER, reason TEXT, data TEXT, ts REAL);
CREATE INDEX IF NOT EXISTS syncs_item ON syncs(item_key);
CREATE TABLE IF NOT EXISTS logs(
  id INTEGER PRIMARY KEY AUTOINCREMENT, ts REAL, item_key TEXT, level TEXT, msg TEXT);
CREATE TABLE IF NOT EXISTS backups(path TEXT PRIMARY KEY, ts REAL);
CREATE TABLE IF NOT EXISTS history(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, ts REAL, event TEXT, detail TEXT);
CREATE TABLE IF NOT EXISTS downloads(
  ref TEXT PRIMARY KEY, client TEXT, dl_id TEXT, item_key TEXT, title TEXT, root TEXT, size_gb REAL, started REAL, released REAL,
  guid TEXT);
CREATE TABLE IF NOT EXISTS jobs(
  seq INTEGER PRIMARY KEY AUTOINCREMENT, kind TEXT, item_key TEXT, state TEXT DEFAULT 'queued', ts REAL, UNIQUE(kind, item_key));
CREATE TABLE IF NOT EXISTS care(
  id TEXT PRIMARY KEY, item_key TEXT, title TEXT, state TEXT, detail TEXT, gpu INTEGER, checked REAL, cleaned INTEGER DEFAULT 0, ts REAL);
CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS rated(app TEXT, id INTEGER, v TEXT, ts REAL, PRIMARY KEY(app, id));
CREATE TABLE IF NOT EXISTS timings(phase TEXT PRIMARY KEY, n INTEGER, total REAL, max REAL);
CREATE TABLE IF NOT EXISTS stagetimes(key TEXT, phase TEXT, secs REAL, PRIMARY KEY(key, phase));
CREATE TABLE IF NOT EXISTS sources_used(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, title TEXT, ts REAL, release TEXT, indexer TEXT, protocol TEXT,
  size_gb REAL, gives TEXT, outcome TEXT, note TEXT);
CREATE TABLE IF NOT EXISTS changes(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, title TEXT, app TEXT, ts REAL, outcome TEXT,
  size_before INTEGER, size_after INTEGER, score_before INTEGER, score_after INTEGER,
  video_before TEXT, video_after TEXT, audio_before TEXT, audio_after TEXT, added TEXT, removed TEXT, sources TEXT, note TEXT);
CREATE INDEX IF NOT EXISTS changes_item ON changes(item_key, outcome);
CREATE INDEX IF NOT EXISTS changes_ts ON changes(outcome, ts);
CREATE INDEX IF NOT EXISTS sources_item ON sources_used(item_key);
CREATE INDEX IF NOT EXISTS history_item ON history(item_key, ts);
CREATE INDEX IF NOT EXISTS logs_item ON logs(item_key, id);
CREATE INDEX IF NOT EXISTS attempts_item ON attempts(item_key);
CREATE INDEX IF NOT EXISTS items_status ON items(status);
CREATE INDEX IF NOT EXISTS releases_item ON releases(item_key);
`

// ItemCols are the columns of the items table (the order of every SELECT).
var ItemCols = []string{"key", "app", "arr_id", "search_id", "title", "path", "size", "mtime", "status", "step", "progress",
	"note", "plan", "checked", "updated", "orig_lang", "profile_id", "season", "episode", "current", "wanted", "series_id",
	"last_names", "last_detail", "last_modified", "available", "fail_count", "arr_score", "decision"}

var itemSel = strings.Join(ItemCols, ",")

// Item is one movie or episode file that Audiograft can work on.
type Item struct {
	Key          string  `json:"key"`
	App          string  `json:"app"`
	ArrID        int     `json:"arr_id"`
	SearchID     int     `json:"search_id"`
	Title        string  `json:"title"`
	Path         string  `json:"path"`
	Size         int64   `json:"size"`
	MTime        float64 `json:"mtime"`
	Status       string  `json:"status"`
	Step         string  `json:"step"`
	Progress     float64 `json:"progress"`
	Note         string  `json:"note"`
	Plan         string  `json:"plan,omitempty"`
	Checked      float64 `json:"checked"`
	Updated      float64 `json:"updated"`
	OrigLang     string  `json:"orig_lang"`
	ProfileID    int     `json:"profile_id"`
	Season       *int    `json:"season"`
	Episode      *int    `json:"episode"`
	Current      string  `json:"current,omitempty"`
	Wanted       string  `json:"wanted"`
	SeriesID     int     `json:"series_id"`
	LastNames    float64 `json:"last_names"`
	LastDetail   float64 `json:"last_detail"`
	LastModified float64 `json:"last_modified"`
	Available    string  `json:"available,omitempty"`
	FailCount    int     `json:"fail_count"`
	ArrScore     *int    `json:"arr_score"`
	Decision     string  `json:"decision,omitempty"`
}

// F is a set of column values to write.
type F map[string]any

// DB is the engine's database (same tables as the Python version).
type DB struct {
	db       *sqlite.DB
	readErrs atomic.Int64 // reads that failed: "no rows" was then not an answer
}

// Now is the current time as seconds since 1970 (like Python's time.time()).
func Now() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// OpenDB opens (or creates) the engine tables inside a SQLite file.
func OpenDB(path string) (*DB, error) {
	h, err := sqlite.Open(path)
	if err != nil {
		return nil, err
	}
	if err := h.Exec(schema); err != nil {
		h.Close()
		return nil, err
	}
	_ = h.Exec("ALTER TABLE changes ADD COLUMN remux TEXT") // (an error means that the column is already there)
	return &DB{db: h}, nil
}

// Close closes the file.
func (d *DB) Close() error { return d.db.Close() }

// x runs one write statement; the error is returned for callers that care.
func (d *DB) x(q string, a ...any) error { return d.db.Exec(q, a...) }

func (d *DB) q(q string, a ...any) []sqlite.Row {
	r, err := d.db.Query(q, a...)
	if err != nil {
		if d.readErrs.Add(1) == 1 {
			log.Printf("the engine's database could not be read: %v", err)
		}
		return nil
	}
	return r
}

// ReadErrors counts the reads that failed since the start. Whoever deletes something because the database holds no
// trace of it compares the count before and after reading.
func (d *DB) ReadErrors() int64 { return d.readErrs.Load() }

func nz(r sqlite.Row, i int) *int {
	if r[i] == nil {
		return nil
	}
	v := int(r.Int(i))
	return &v
}

func itemOf(r sqlite.Row) Item {
	return Item{Key: r.Str(0), App: r.Str(1), ArrID: int(r.Int(2)), SearchID: int(r.Int(3)), Title: r.Str(4), Path: r.Str(5),
		Size: r.Int(6), MTime: r.Float(7), Status: r.Str(8), Step: r.Str(9), Progress: r.Float(10), Note: r.Str(11),
		Plan: r.Str(12), Checked: r.Float(13), Updated: r.Float(14), OrigLang: r.Str(15), ProfileID: int(r.Int(16)),
		Season: nz(r, 17), Episode: nz(r, 18), Current: r.Str(19), Wanted: r.Str(20), SeriesID: int(r.Int(21)),
		LastNames: r.Float(22), LastDetail: r.Float(23), LastModified: r.Float(24), Available: r.Str(25),
		FailCount: int(r.Int(26)), ArrScore: nz(r, 27), Decision: r.Str(28)}
}

func isCol(k string) bool {
	for _, c := range ItemCols {
		if c == k && k != "key" {
			return true
		}
	}
	return false
}

// plain turns a pointer into the value it points to (nil stays NULL): the SQLite binding takes plain values only.
func plain(v any) any {
	switch p := v.(type) {
	case *int:
		if p == nil {
			return nil
		}
		return *p
	case *int64:
		if p == nil {
			return nil
		}
		return *p
	case *float64:
		if p == nil {
			return nil
		}
		return *p
	case *string:
		if p == nil {
			return nil
		}
		return *p
	}
	return v
}

// UpsertItem creates the item when missing, then writes the given columns.
func (d *DB) UpsertItem(key string, f F) {
	_ = d.x("INSERT OR IGNORE INTO items(key) VALUES(?)", key)
	d.UpdateItem(key, f)
}

// RefreshItem writes what Radarr/Sonarr say of a file without touching the date its waiting time is counted from.
func (d *DB) RefreshItem(key string, f F) {
	var was any
	if r := d.q("SELECT updated FROM items WHERE key=?", key); len(r) > 0 {
		was = r[0][0]
	}
	d.UpdateItem(key, f)
	if was != nil {
		_ = d.x("UPDATE items SET updated=? WHERE key=?", was, key)
	}
}

// UpdateItem writes known columns of one item (unknown names are ignored) and stamps `updated`.
func (d *DB) UpdateItem(key string, f F) {
	var cols []string
	var args []any
	for k, v := range f {
		if !isCol(k) {
			continue
		}
		cols = append(cols, k+"=?")
		args = append(args, plain(v))
	}
	if len(cols) == 0 {
		return
	}
	cols = append(cols, "updated=?")
	args = append(args, Now(), key)
	_ = d.x("UPDATE items SET "+strings.Join(cols, ", ")+" WHERE key=?", args...)
}

// SetStep records where the work on a file is. It is called at every look at a download, many times a minute: the row is
// written only when something changed, or once a minute as a sign of life, which spares the drive.
func (d *DB) SetStep(key, step string, pct float64) {
	now := Now()
	_ = d.x("UPDATE items SET step=?, progress=?, updated=? WHERE key=? AND (step IS NOT ? OR progress IS NOT ? OR updated IS NULL OR updated < ?)",
		step, pct, now, key, step, pct, now-60)
}

// DeleteItem removes an item (its releases and history stay until Prune).
func (d *DB) DeleteItem(key string) { _ = d.x("DELETE FROM items WHERE key=?", key) }

// perFile are the notes of the kv table that belong to one file: they follow its key, and go with it.
var perFile = []string{atlasPrefix, rescueKey, anchorKey, "dubs:", "signs:", "chapters:", "odd:"}

// Rekey gives a file its new key, with everything known about it (the new key must be free).
func (d *DB) Rekey(old, nw string) {
	_ = d.x("UPDATE items SET key=? WHERE key=?", nw, old)
	for _, t := range []string{"releases", "attempts", "syncs", "logs", "history", "downloads", "jobs", "care", "sources_used", "changes"} {
		_ = d.x("UPDATE OR REPLACE "+t+" SET item_key=? WHERE item_key=?", nw, old)
	}
	_ = d.x("UPDATE OR REPLACE stagetimes SET key=? WHERE key=?", nw, old)
	for _, p := range append([]string{"replace:"}, perFile...) { // (what was asked for a file ends by itself: see endAbsent)
		_ = d.x("UPDATE OR REPLACE kv SET k=? WHERE k=?", p+nw, p+old)
	}
}

// GetItem returns one item, or nil.
func (d *DB) GetItem(key string) *Item {
	r := d.q("SELECT "+itemSel+" FROM items WHERE key=?", key)
	if len(r) == 0 {
		return nil
	}
	it := itemOf(r[0])
	return &it
}

// ListItems returns every item sorted by title.
func (d *DB) ListItems() []Item {
	return d.items("SELECT " + itemSel + " FROM items ORDER BY title COLLATE NOCASE")
}

func (d *DB) items(q string, a ...any) []Item {
	var out []Item
	for _, r := range d.q(q, a...) {
		out = append(out, itemOf(r))
	}
	return out
}

// ItemsWithStatus returns the items in one of these states, the longest untouched first.
func (d *DB) ItemsWithStatus(statuses ...string) []Item {
	ph := strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",")
	a := make([]any, len(statuses))
	for i, s := range statuses {
		a[i] = s
	}
	return d.items("SELECT "+itemSel+" FROM items WHERE status IN ("+ph+") ORDER BY updated", a...)
}

// DueItems are the files to look at: not busy/skipped/failed, never checked or checked before recheckBefore.
func (d *DB) DueItems(recheckBefore float64) []Item {
	return d.items("SELECT "+itemSel+" FROM items WHERE status NOT IN ('queued','running','awaiting_approval','skipped','failed','ready') "+
		"AND COALESCE(checked,0) < ?", recheckBefore)
}

// ReadyItems are the files whose preparation is done and that wait for a download slot.
func (d *DB) ReadyItems() []Item {
	return d.items("SELECT " + itemSel + " FROM items WHERE status='ready'")
}

// AddTiming adds one measured duration (seconds) to a phase: where the time goes.
func (d *DB) AddTiming(phase string, secs float64) {
	if secs < 0.05 {
		return
	}
	_ = d.x("INSERT INTO timings(phase,n,total,max) VALUES(?,1,?,?) ON CONFLICT(phase) DO UPDATE SET n=n+1, total=total+?, max=MAX(max,?)",
		phase, secs, secs, secs, secs)
}

// SetStage keeps how long one step took for one file (prepare, ready, download, assemble; ready_at = when it became ready).
func (d *DB) SetStage(key, phase string, secs float64) {
	_ = d.x("INSERT INTO stagetimes(key,phase,secs) VALUES(?,?,?) ON CONFLICT(key,phase) DO UPDATE SET secs=?", key, phase, secs, secs)
}

// AddStage adds to the time a named step took for a file (a step can come back several times).
func (d *DB) AddStage(key, phase string, secs float64) {
	_ = d.x("INSERT INTO stagetimes(key,phase,secs) VALUES(?,?,?) ON CONFLICT(key,phase) DO UPDATE SET secs=secs+?", key, phase, secs, secs)
}

// StageTimes are the durations kept for a file.
func (d *DB) StageTimes(key string) map[string]float64 {
	out := map[string]float64{}
	for _, r := range d.q("SELECT phase,secs FROM stagetimes WHERE key=?", key) {
		out[r.Str(0)] = r.Float(1)
	}
	return out
}

// ClearStages forgets the durations of a file (a new round begins).
func (d *DB) ClearStages(key string) { _ = d.x("DELETE FROM stagetimes WHERE key=?", key) }

// Timing is the total of one phase.
type Timing struct {
	Phase string  `json:"phase"`
	N     int     `json:"n"`
	Total float64 `json:"total"`
	Max   float64 `json:"max"`
}

// Timings lists every phase, the most time-consuming first.
func (d *DB) Timings() []Timing {
	out := []Timing{}
	for _, r := range d.q("SELECT phase,n,total,max FROM timings ORDER BY total DESC") {
		out = append(out, Timing{r.Str(0), int(r.Int(1)), r.Float(2), r.Float(3)})
	}
	return out
}

// Counts is the number of items per status.
func (d *DB) Counts() map[string]int {
	out := map[string]int{}
	for _, r := range d.q("SELECT status, COUNT(*) FROM items GROUP BY status") {
		out[r.Str(0)] = int(r.Int(1))
	}
	return out
}

// Job is one entry of the journal: what was running or waiting, so a restart can carry on.
type Job struct {
	Seq   int
	Kind  string
	Key   string
	State string
}

// JobAdd writes a job down (once: asking again keeps its place in line).
func (d *DB) JobAdd(kind, key string) {
	_ = d.x("INSERT OR IGNORE INTO jobs(kind,item_key,state,ts) VALUES(?,?,'queued',?)", kind, key, Now())
}

// JobState sets 'queued' or 'running'.
func (d *DB) JobState(kind, key, state string) {
	_ = d.x("UPDATE jobs SET state=?, ts=? WHERE kind=? AND item_key=?", state, Now(), kind, key)
}

// JobDone removes a job: it is no longer to be resumed.
func (d *DB) JobDone(kind, key string) {
	_ = d.x("DELETE FROM jobs WHERE kind=? AND item_key=?", kind, key)
}

// JobsOpen lists the jobs not finished, those that were running first.
func (d *DB) JobsOpen() []Job {
	var out []Job
	for _, r := range d.q("SELECT seq,kind,item_key,state FROM jobs ORDER BY (state='running') DESC, seq") {
		out = append(out, Job{int(r.Int(0)), r.Str(1), r.Str(2), r.Str(3)})
	}
	return out
}

// ResetStale: after a restart, files that were busy and have an open job go back in line (status 'queued', step and
// progress kept); any other busy file goes back to 'wanted'. Returns the resumable jobs.
func (d *DB) ResetStale() []Job {
	open := d.JobsOpen()
	keys := map[string]bool{}
	for _, j := range open {
		keys[j.Key] = true
	}
	for _, it := range d.ItemsWithStatus("queued", "running") {
		if keys[it.Key] {
			_ = d.x("UPDATE items SET status='queued' WHERE key=?", it.Key)
		} else {
			_ = d.x("UPDATE items SET status='wanted', step='', progress=0, checked=? WHERE key=?", stillDue(it.Checked), it.Key)
		}
	}
	return open
}

// stillDue is the date of the last look of a file whose work was interrupted. When it is recent, that work was a new try
// after a failure: the date is forgotten, or the file would only be looked at again after months.
func stillDue(checked float64) float64 {
	if Now()-checked < givenUpDays*86400 {
		return 0
	}
	return checked
}

// KVGet reads a stored JSON value into out; false when missing or unreadable.
func (d *DB) KVGet(k string, out any) bool {
	r := d.q("SELECT v FROM kv WHERE k=?", k)
	if len(r) == 0 {
		return false
	}
	return json.Unmarshal([]byte(r[0].Str(0)), out) == nil
}

// KVSet stores a JSON-able value.
func (d *DB) KVSet(k string, v any) {
	b, _ := json.Marshal(v)
	_ = d.x("INSERT OR REPLACE INTO kv(k,v) VALUES(?,?)", k, string(b))
}

// KVDel forgets a value.
func (d *DB) KVDel(k string) { _ = d.x("DELETE FROM kv WHERE k=?", k) }

// KVPrefix returns the values (as JSON text) whose name starts with p.
func (d *DB) KVPrefix(p string) map[string]string {
	out := map[string]string{}
	for _, r := range d.q("SELECT k,v FROM kv WHERE substr(k,1,?)=?", len(p), p) {
		out[r.Str(0)] = r.Str(1)
	}
	return out
}

// Prune trims what grows forever: logs, attempts, history, releases of vanished items.
func (d *DB) Prune(logDays, keepLogs int) {
	_ = d.x("DELETE FROM logs WHERE ts < ? OR id < (SELECT COALESCE(MAX(id),0) - ? FROM logs)", Now()-float64(logDays)*86400, keepLogs)
	_ = d.x("DELETE FROM attempts WHERE item_key NOT IN (SELECT key FROM items)")
	_ = d.x("DELETE FROM syncs WHERE item_key NOT IN (SELECT key FROM items)")
	_ = d.x("DELETE FROM history WHERE item_key NOT IN (SELECT key FROM items) OR (item_key IS NULL AND (ts < ? OR id < (SELECT COALESCE(MAX(id),0) - 20000 FROM history)))", Now()-180*86400)
	_ = d.x("DELETE FROM releases WHERE item_key NOT IN (SELECT key FROM items)")
	_ = d.x("DELETE FROM releases WHERE last_seen < ? AND status<>'failed' AND COALESCE(probed,0)<=0", Now()-200*86400) // not offered any more, and never read
	_ = d.x("DELETE FROM care WHERE item_key NOT IN (SELECT key FROM items)")
	for _, p := range perFile {
		_ = d.x("DELETE FROM kv WHERE substr(k,1,?)=? AND substr(k,?) NOT IN (SELECT key FROM items)", len(p), p, len(p)+1)
	}
	_ = d.x("DELETE FROM kv WHERE substr(k,1,13)='true_picture|'") // a measure that was given up (2.81)
	_ = d.x("DELETE FROM changes WHERE outcome='failed' AND id < (SELECT COALESCE(MAX(id),0) - 5000 FROM changes)")
}

// ---- downloads written down

// Dl is one written-down download.
type Dl struct {
	Ref, Client, ID, ItemKey, Title, Root, GUID string
	SizeGB, Started, Released                   float64
	IsReleased                                  bool
}

// DlAdd writes down a download that was just started.
func (d *DB) DlAdd(client, id, itemKey, title string, sizeGB float64, guid string) {
	title = short(title, 200) // by characters: cutting bytes could split an accented letter in two
	_ = d.x("INSERT OR REPLACE INTO downloads(ref,client,dl_id,item_key,title,root,size_gb,started,released,guid) VALUES(?,?,?,?,?,?,?,?,NULL,?)",
		client+":"+id, client, id, itemKey, title, "", sizeGB, Now(), guid)
}

// DlRoot remembers where a finished download sits on disk.
func (d *DB) DlRoot(client, id, root string) {
	_ = d.x("UPDATE downloads SET root=? WHERE ref=?", root, client+":"+id)
}

// DlRelease marks a download as no longer needed.
func (d *DB) DlRelease(client, id string) {
	_ = d.x("UPDATE downloads SET released=? WHERE ref=?", Now(), client+":"+id)
}

// DlHeld is how many downloads of this file are already kept (the earlier versions fetched for it).
func (d *DB) DlHeld(itemKey string) int {
	r := d.q("SELECT COUNT(*) FROM downloads WHERE item_key=? AND released IS NULL", itemKey)
	if len(r) == 0 {
		return 0
	}
	return int(r[0].Int(0))
}

// DlForget drops a written-down download for good.
func (d *DB) DlForget(ref string) { _ = d.x("DELETE FROM downloads WHERE ref=?", ref) }

func dlOf(r sqlite.Row) Dl {
	return Dl{Ref: r.Str(0), Client: r.Str(1), ID: r.Str(2), ItemKey: r.Str(3), Title: r.Str(4), Root: r.Str(5),
		SizeGB: r.Float(6), Started: r.Float(7), Released: r.Float(8), IsReleased: r[8] != nil, GUID: r.Str(9)}
}

const dlSel = "ref,client,dl_id,item_key,title,root,size_gb,started,released,guid"

// DlByID is the written-down download of a client's job (nil when unknown).
func (d *DB) DlByID(client, id string) *Dl {
	r := d.q("SELECT "+dlSel+" FROM downloads WHERE ref=?", client+":"+id)
	if len(r) == 0 {
		return nil
	}
	x := dlOf(r[0])
	return &x
}

// DlFind is the newest download still needed that was started for this file and this release.
func (d *DB) DlFind(itemKey, guid string) *Dl {
	r := d.q("SELECT "+dlSel+" FROM downloads WHERE item_key=? AND guid=? AND released IS NULL ORDER BY started DESC LIMIT 1", itemKey, guid)
	if len(r) == 0 {
		return nil
	}
	x := dlOf(r[0])
	return &x
}

// DlRows returns every written-down download.
func (d *DB) DlRows() []Dl {
	var out []Dl
	for _, r := range d.q("SELECT " + dlSel + " FROM downloads") {
		out = append(out, dlOf(r))
	}
	return out
}

// ---- history, logs, sources, changes

// AddHistory appends an event to the permanent history of an item (key "" = general).
func (d *DB) AddHistory(key, event, detail string) {
	var k any = key
	if key == "" {
		k = nil
	}
	_ = d.x("INSERT INTO history(item_key,ts,event,detail) VALUES(?,?,?,?)", k, Now(), event, detail)
}

// HistoryLine is one event.
type HistoryLine struct {
	TS     float64 `json:"ts"`
	Event  string  `json:"event"`
	Detail string  `json:"detail"`
}

// History returns the events of one item, newest first.
func (d *DB) History(key string, limit int) []HistoryLine {
	var out []HistoryLine
	for _, r := range d.q("SELECT ts,event,detail FROM history WHERE item_key=? ORDER BY id DESC LIMIT ?", key, limit) {
		out = append(out, HistoryLine{r.Float(0), r.Str(1), r.Str(2)})
	}
	return out
}

// LogLine is one line of the log.
type LogLine struct {
	ID    int     `json:"id"`
	TS    float64 `json:"ts"`
	Key   string  `json:"item_key"`
	Level string  `json:"level"`
	Msg   string  `json:"msg"`
}

// Log writes a message to the logs table (key "" = general).
func (d *DB) Log(key, level, msg string) {
	var k any = key
	if key == "" {
		k = nil
	}
	_ = d.x("INSERT INTO logs(ts,item_key,level,msg) VALUES(?,?,?,?)", Now(), k, level, clients.Redact(msg))
}

// Logs returns log lines after an id, oldest first; key "" = every line.
func (d *DB) Logs(key string, after, limit int) []LogLine {
	var rows []sqlite.Row
	if key != "" {
		rows = d.q("SELECT id,ts,item_key,level,msg FROM logs WHERE id>? AND item_key=? ORDER BY id DESC LIMIT ?", after, key, limit)
	} else {
		rows = d.q("SELECT id,ts,item_key,level,msg FROM logs WHERE id>? ORDER BY id DESC LIMIT ?", after, limit)
	}
	out := make([]LogLine, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		out = append(out, LogLine{int(r.Int(0)), r.Float(1), r.Str(2), r.Str(3), r.Str(4)})
	}
	return out
}

// Troubles are the warnings and errors written since a moment, the oldest first.
func (d *DB) Troubles(since float64, most int) (out []LogLine) {
	for _, r := range d.q("SELECT id,ts,item_key,level,msg FROM logs WHERE ts>=? AND level IN ('warning','warn','error') ORDER BY id DESC LIMIT ?", since, most) {
		out = append(out, LogLine{int(r.Int(0)), r.Float(1), r.Str(2), r.Str(3), r.Str(4)})
	}
	slices.Reverse(out)
	return out
}

// AddSource writes the long-term memory of which release gave what (never the file itself).
func (d *DB) AddSource(key, title, release, indexer, protocol string, sizeGB float64, gives []string, outcome, note string) {
	note = short(note, 300)
	g, _ := json.Marshal(gives)
	_ = d.x("INSERT INTO sources_used(item_key,title,ts,release,indexer,protocol,size_gb,gives,outcome,note) VALUES(?,?,?,?,?,?,?,?,?,?)",
		key, title, Now(), release, indexer, protocol, sizeGB, string(g), outcome, note)
}

// Change is one line of the History page.
type Change struct {
	ID          int       `json:"id"`
	Key         string    `json:"item_key"`
	Title       string    `json:"title"`
	App         string    `json:"app"`
	TS          float64   `json:"ts"`
	Outcome     string    `json:"outcome"`
	SizeBefore  *int64    `json:"size_before"`
	SizeAfter   *int64    `json:"size_after"`
	ScoreBefore *int      `json:"score_before"`
	ScoreAfter  *int      `json:"score_after"`
	VideoBefore string    `json:"video_before"`
	VideoAfter  string    `json:"video_after"`
	AudioBefore []string  `json:"audio_before"`
	AudioAfter  []string  `json:"audio_after"`
	Added       []string  `json:"added"`
	Removed     []string  `json:"removed"`
	Sources     any       `json:"sources"`
	Note        string    `json:"note"`
	Remux       *RemuxRef `json:"remux,omitempty"`
}

// RemuxRef is the biggest Remux seen for a title: the size of reference of the History.
type RemuxRef struct {
	Size  int64   `json:"size"`
	Res   string  `json:"res"`
	Kbps  float64 `json:"kbps,omitempty"`  // its video bit rate
	Share float64 `json:"share,omitempty"` // the video of the new file, in % of the video of the Remux
	Limit float64 `json:"limit,omitempty"` // the limit of the settings, in %
}

// BiggestRemux is the size of the largest Remux of one resolution among the versions seen for a file (0 = none).
func (d *DB) BiggestRemux(key, res string) int64 {
	r := d.q("SELECT MAX(size) FROM releases WHERE item_key=? AND title LIKE '%remux%' AND title LIKE ? AND COALESCE(raw,'') NOT LIKE '%\"fullSeason\":true%'", key, "%"+res+"%")
	if res == "" || len(r) == 0 {
		return 0
	}
	return r[0].Int(0)
}

// AddChange writes one line of the History: outcome 'applied', 'failed' or 'nothing' (only the latest 'nothing' of a
// file is kept).
func (d *DB) AddChange(key, outcome string, c Change) {
	title, app := key, ""
	if it := d.GetItem(key); it != nil {
		title, app = it.Title, it.App
	}
	if outcome == "nothing" {
		_ = d.x("DELETE FROM changes WHERE item_key=? AND outcome='nothing'", key)
	}
	js := func(v any) any {
		b, _ := json.Marshal(v)
		return string(b)
	}
	note := wholeLines(c.Note, 700)
	src := c.Sources
	if src == nil {
		src = []any{}
	}
	var sb, sa any
	if c.SizeBefore != nil {
		sb = *c.SizeBefore
	}
	if c.SizeAfter != nil {
		sa = *c.SizeAfter
	}
	remux := ""
	if c.Remux != nil {
		remux = js(c.Remux).(string)
	}
	var scb, sca any
	if c.ScoreBefore != nil {
		scb = *c.ScoreBefore
	}
	if c.ScoreAfter != nil {
		sca = *c.ScoreAfter
	}
	_ = d.x("INSERT INTO changes(item_key,title,app,ts,outcome,size_before,size_after,score_before,score_after,video_before,video_after,"+
		"audio_before,audio_after,added,removed,sources,note,remux) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
		key, title, app, Now(), outcome, sb, sa, scb, sca, c.VideoBefore, c.VideoAfter, js(nz1(c.AudioBefore)), js(nz1(c.AudioAfter)),
		js(nz1(c.Added)), js(nz1(c.Removed)), js(src), note, remux)
}

func nz1(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// Changes returns History lines of one outcome, newest first, optionally filtered by a part of the title.
func (d *DB) Changes(outcome, query string, limit, offset int) (int, []Change) {
	return d.ChangesBetween(outcome, query, 0, 0, limit, offset)
}

// ChangesBetween is the same for the lines written from a moment up to another (seconds since 1970; 0 = no limit).
func (d *DB) ChangesBetween(outcome, query string, since, until float64, limit, offset int) (int, []Change) {
	where, args := "outcome=?", []any{outcome}
	if since > 0 {
		where += " AND ts>=?"
		args = append(args, since)
	}
	if until > 0 {
		where += " AND ts<?"
		args = append(args, until)
	}
	if query != "" {
		where += ` AND plain(title) LIKE ? ESCAPE '\'`
		args = append(args, sqlite.Like(query))
	}
	total := 0
	if r := d.q("SELECT COUNT(*) FROM changes WHERE "+where, args...); len(r) > 0 {
		total = int(r[0].Int(0))
	}
	args = append(args, limit, offset)
	return total, d.changeRows(where, args)
}

// ChangesOf is every change made to one file, oldest first.
func (d *DB) ChangesOf(key string) []Change {
	rows := d.changeRows("item_key=?", []any{key, 100, 0})
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

func (d *DB) changeRows(where string, args []any) []Change {
	var out []Change
	for _, r := range d.q("SELECT id,item_key,title,app,ts,outcome,size_before,size_after,score_before,score_after,video_before,video_after,"+
		"audio_before,audio_after,added,removed,sources,note,remux FROM changes WHERE "+where+" ORDER BY ts DESC LIMIT ? OFFSET ?", args...) {
		c := Change{ID: int(r.Int(0)), Key: r.Str(1), Title: r.Str(2), App: r.Str(3), TS: r.Float(4), Outcome: r.Str(5),
			ScoreBefore: nz(r, 8), ScoreAfter: nz(r, 9), VideoBefore: r.Str(10), VideoAfter: r.Str(11), Note: r.Str(17)}
		if r[6] != nil {
			v := r.Int(6)
			c.SizeBefore = &v
		}
		if r[7] != nil {
			v := r.Int(7)
			c.SizeAfter = &v
		}
		for i, dst := range []*[]string{&c.AudioBefore, &c.AudioAfter, &c.Added, &c.Removed} {
			*dst = []string{}
			_ = json.Unmarshal([]byte(r.Str(12+i)), dst)
		}
		_ = json.Unmarshal([]byte(r.Str(16)), &c.Sources)
		if s := r.Str(18); s != "" {
			_ = json.Unmarshal([]byte(s), &c.Remux)
		}
		out = append(out, c)
	}
	return out
}

// ChangeCounts is the number of History lines per outcome.
func (d *DB) ChangeCounts() map[string]int {
	out := map[string]int{}
	for _, r := range d.q("SELECT outcome, COUNT(*) FROM changes GROUP BY outcome") {
		out[r.Str(0)] = int(r.Int(1))
	}
	return out
}

// CountsSince is the same since a moment (seconds since 1970, 0 = the beginning).
func (d *DB) CountsSince(since float64) map[string]int {
	out := map[string]int{}
	for _, r := range d.q("SELECT outcome, COUNT(*) FROM changes WHERE ts>=? GROUP BY outcome", since) {
		out[r.Str(0)] = int(r.Int(1))
	}
	return out
}

// FirstResults is when each file got its first result since that moment; a file that was really made counts whenever it was.
func (d *DB) FirstResults(since float64) map[string]float64 {
	out := map[string]float64{}
	for _, r := range d.q("SELECT item_key, MIN(ts) FROM changes WHERE ts>=? OR outcome='applied' GROUP BY item_key", since) {
		out[r.Str(0)] = r.Float(1)
	}
	return out
}

// CountSince counts the lines of the History of one outcome written since a moment (seconds since 1970).
func (d *DB) CountSince(outcome string, since float64) int {
	if r := d.q("SELECT COUNT(*) FROM changes WHERE outcome=? AND ts>=?", outcome, since); len(r) > 0 {
		return int(r[0].Int(0))
	}
	return 0
}

// ---- releases (the release database), attempts, backups

// Release is a release seen online for an item.
type Release struct {
	Guid, Title, Indexer, Protocol, Info, Raw, Status string
	Size                                              int64
	Seeders, CFScore, Probed                          int
}

// SaveRelease stores or refreshes one release seen online (only what is needed to download it later is kept in raw).
func (d *DB) SaveRelease(key string, r Rel) {
	now := Now()
	raw, _ := json.Marshal(r)
	if len(d.q("SELECT guid FROM releases WHERE item_key=? AND guid=?", key, r.GUID)) > 0 {
		_ = d.x("UPDATE releases SET last_seen=?, seeders=?, cf_score=?, raw=? WHERE item_key=? AND guid=?", now, r.Seeders, r.CFScore, string(raw), key, r.GUID)
		return
	}
	_ = d.x("INSERT INTO releases(item_key,guid,title,indexer,protocol,size,seeders,cf_score,first_seen,last_seen,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
		key, r.GUID, r.Title, r.Indexer, r.Protocol, r.Size, r.Seeders, r.CFScore, now, now, string(raw))
}

// SetReleaseInfo attaches the measured content of a release and how deeply it was checked (probed < 0 = unchanged).
func (d *DB) SetReleaseInfo(key, guid string, info any, probed int) {
	b, _ := json.Marshal(info)
	if probed >= 0 {
		_ = d.x("UPDATE releases SET info=?, probed=? WHERE item_key=? AND guid=?", string(b), probed, key, guid)
	} else {
		_ = d.x("UPDATE releases SET info=? WHERE item_key=? AND guid=?", string(b), key, guid)
	}
}

// MarkRelease sets a release's status (for example 'failed').
func (d *DB) MarkRelease(key, guid, status string) {
	_ = d.x("UPDATE releases SET status=? WHERE item_key=? AND guid=?", status, key, guid)
}

// UnfailReleases gives the versions that failed another chance.
func (d *DB) UnfailReleases(key string) {
	_ = d.x("UPDATE releases SET status='seen' WHERE item_key=? AND status='failed'", key)
}

// ListReleases returns the releases seen for an item, best score first.
func (d *DB) ListReleases(key string) []Release {
	var out []Release
	for _, r := range d.q("SELECT guid,title,indexer,protocol,size,seeders,cf_score,info,probed,status,raw FROM releases WHERE item_key=? ORDER BY cf_score DESC, seeders DESC", key) {
		out = append(out, Release{Guid: r.Str(0), Title: r.Str(1), Indexer: r.Str(2), Protocol: r.Str(3), Size: r.Int(4),
			Seeders: int(r.Int(5)), CFScore: int(r.Int(6)), Info: r.Str(7), Probed: int(r.Int(8)), Status: r.Str(9), Raw: r.Str(10)})
	}
	return out
}

// AddAttempt remembers that a release was tried for an item, and the outcome.
func (d *DB) AddAttempt(key, guid, title, result, reason string) {
	_ = d.x("INSERT INTO attempts(item_key,guid,title,result,reason,ts) VALUES(?,?,?,?,?,?)", key, guid, title, result, reason, Now())
}

// TriedGuids are the releases already tried (and failed or rejected) for an item.
func (d *DB) TriedGuids(key string) map[string]bool {
	out := map[string]bool{}
	for _, r := range d.q("SELECT guid FROM attempts WHERE item_key=?", key) {
		out[r.Str(0)] = true
	}
	return out
}

// Attempts returns what was tried for an item, newest first.
func (d *DB) Attempts(key string) []map[string]any {
	var out []map[string]any
	for _, r := range d.q("SELECT guid,title,result,reason,ts FROM attempts WHERE item_key=? ORDER BY id DESC LIMIT 100", key) {
		out = append(out, map[string]any{"guid": r.Str(0), "title": r.Str(1), "result": r.Str(2), "reason": r.Str(3), "ts": r.Float(4)})
	}
	return out
}

// AddSync keeps what was measured when a version's sound was compared with the file's (the last measure per version).
func (d *DB) AddSync(key, title string, ok bool, reason, data string) {
	_ = d.x("DELETE FROM syncs WHERE item_key=? AND title=?", key, title)
	_ = d.x("INSERT INTO syncs(item_key,title,ok,reason,data,ts) VALUES(?,?,?,?,?,?)", key, title, ok, reason, data, Now())
	_ = d.x("DELETE FROM syncs WHERE item_key=? AND id NOT IN (SELECT id FROM syncs WHERE item_key=? ORDER BY id DESC LIMIT 12)", key, key)
}

// Syncs returns the sound comparisons of an item, newest first; data is the stored measure (JSON).
func (d *DB) Syncs(key string) []map[string]any {
	out := []map[string]any{}
	for _, r := range d.q("SELECT title,ok,reason,data,ts FROM syncs WHERE item_key=? ORDER BY id DESC", key) {
		out = append(out, map[string]any{"title": r.Str(0), "ok": r.Int(1) != 0, "reason": r.Str(2), "data": json.RawMessage(r.Str(3)), "ts": r.Float(4)})
	}
	return out
}

// AttemptCount is how many versions were tried for an item (the page asks every few seconds: the rows are not read).
func (d *DB) AttemptCount(key string) int {
	if r := d.q("SELECT COUNT(*) FROM attempts WHERE item_key=?", key); len(r) > 0 {
		return int(r[0].Int(0))
	}
	return 0
}

// ForgetTries forgets the attempts of an item, but not the versions its owner refused.
func (d *DB) ForgetTries(key string) {
	_ = d.x("DELETE FROM attempts WHERE item_key=? AND result<>'rejected'", key)
}

// ClearAttempts forgets the attempts of an item.
func (d *DB) ClearAttempts(key string) { _ = d.x("DELETE FROM attempts WHERE item_key=?", key) }

// AddBackup remembers a safety copy of an original file.
func (d *DB) AddBackup(path string) {
	_ = d.x("INSERT OR REPLACE INTO backups(path,ts) VALUES(?,?)", path, Now())
}

// OldBackups are the backups older than N days.
func (d *DB) OldBackups(days int) []string {
	var out []string
	for _, r := range d.q("SELECT path FROM backups WHERE ts<?", Now()-float64(days)*86400) {
		out = append(out, r.Str(0))
	}
	return out
}

// DelBackup forgets a backup.
func (d *DB) DelBackup(path string) { _ = d.x("DELETE FROM backups WHERE path=?", path) }

// wholeLines keeps the first lines of a text, never a piece of one (unless the first is too long by itself).
func wholeLines(s string, max int) string {
	if len([]rune(s)) <= max {
		return s
	}
	cut := string([]rune(s)[:max])
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		return cut[:i]
	}
	return short(s, max)
}

// TreatedSince counts the files whose work ended since a moment, whatever became of them after ("analyse everything again").
func (d *DB) TreatedSince(ts float64) int {
	if r := d.q("SELECT COUNT(DISTINCT item_key) FROM changes WHERE ts>=?", ts); len(r) > 0 {
		return int(r[0].Int(0))
	}
	return 0
}

// CheckedSince counts the files that were looked at since a moment.
func (d *DB) CheckedSince(ts float64) int {
	if r := d.q("SELECT COUNT(*) FROM items WHERE checked>=? AND status NOT IN ('queued','running','ready','awaiting_approval')", ts); len(r) > 0 {
		return int(r[0].Int(0))
	}
	return 0
}
