"""SQLite storage: items (movies/episodes), release database, attempts, logs, backups."""
import json
import logging
import sqlite3
import threading
import time

log = logging.getLogger("audiograft")

ITEM_COLS = ["app", "arr_id", "search_id", "title", "path", "size", "mtime", "status", "step", "progress",
             "note", "plan", "checked", "updated", "orig_lang", "profile_id", "season", "episode",
             "current", "wanted", "series_id", "last_names", "last_detail", "last_modified", "available",
             "fail_count", "arr_score", "decision"]

SCHEMA = """
CREATE TABLE IF NOT EXISTS items(
  key TEXT PRIMARY KEY, app TEXT, arr_id INTEGER, search_id INTEGER, title TEXT, path TEXT,
  size INTEGER, mtime REAL, status TEXT DEFAULT 'new', step TEXT, progress REAL DEFAULT 0, note TEXT,
  plan TEXT, checked REAL DEFAULT 0, updated REAL DEFAULT 0, orig_lang TEXT, profile_id INTEGER,
  season INTEGER, episode INTEGER, current TEXT, wanted TEXT, series_id INTEGER);
CREATE TABLE IF NOT EXISTS releases(
  item_key TEXT, guid TEXT, title TEXT, indexer TEXT, protocol TEXT, size INTEGER, seeders INTEGER,
  cf_score INTEGER, info TEXT, probed INTEGER DEFAULT 0, status TEXT DEFAULT 'seen',
  first_seen REAL, last_seen REAL, raw TEXT, PRIMARY KEY(item_key, guid));
CREATE TABLE IF NOT EXISTS attempts(
  id INTEGER PRIMARY KEY AUTOINCREMENT, item_key TEXT, guid TEXT, title TEXT, result TEXT, reason TEXT, ts REAL);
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
CREATE TABLE IF NOT EXISTS kv(k TEXT PRIMARY KEY, v TEXT);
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
"""
NEW_ITEM_COLUMNS = {"last_names": "REAL DEFAULT 0", "last_detail": "REAL DEFAULT 0", "last_modified": "REAL DEFAULT 0",
                    "available": "TEXT", "fail_count": "INTEGER DEFAULT 0", "arr_score": "INTEGER", "decision": "TEXT"}


class DB:
    """SQLite storage: items, releases seen online, attempts, logs, history, backups, downloads, sources_used.

    One write connection guarded by an RLock (writes are short) plus one read-only connection per thread, so the web page
    never waits for a worker. WAL mode makes both safe together.
    """
    def __init__(self, path):
        self.lock = threading.RLock()
        self.path = path
        self._local = threading.local()           # one read-only connection per thread: reads never wait for writes
        self.conn = sqlite3.connect(path, check_same_thread=False)
        self.conn.row_factory = sqlite3.Row
        with self.lock:
            self.conn.execute("PRAGMA journal_mode=WAL")
            self.conn.execute("PRAGMA synchronous=NORMAL")      # safe with WAL, much faster writes
            self.conn.executescript(SCHEMA)
            have = {r["name"] for r in self.conn.execute("PRAGMA table_info(items)").fetchall()}
            for col, typ in NEW_ITEM_COLUMNS.items():        # databases made by an older version
                if col not in have:
                    self.conn.execute(f"ALTER TABLE items ADD COLUMN {col} {typ}")
            have_dl = {r["name"] for r in self.conn.execute("PRAGMA table_info(downloads)").fetchall()}
            if "guid" not in have_dl:                          # databases made before downloads could be picked up again
                self.conn.execute("ALTER TABLE downloads ADD COLUMN guid TEXT")
            self.conn.commit()

    def x(self, sql, args=()):
        """Execute one write statement and commit. Returns the cursor."""
        with self.lock:
            cur = self.conn.execute(sql, args)
            self.conn.commit()
            return cur

    def _reader(self):
        """The read-only connection of the calling thread (created on first use)."""
        if self.path == ":memory:":
            return self.conn
        c = getattr(self._local, "conn", None)
        if c is None:
            c = self._local.conn = sqlite3.connect(self.path)
            c.row_factory = sqlite3.Row
        return c

    def q(self, sql, args=()):
        """Run a SELECT and return the rows as plain dicts."""
        return [dict(r) for r in self._reader().execute(sql, args).fetchall()]

    # ---- items
    def upsert_item(self, key, **f):
        """Create the item if it does not exist, then update the given columns."""
        with self.lock:
            if not self.q("SELECT key FROM items WHERE key=?", (key,)):
                self.x("INSERT INTO items(key) VALUES(?)", (key,))
            self.update_item(key, **f)

    def update_item(self, key, **f):
        """Update known columns of one item (unknown names are ignored, which also makes the SQL safe) and stamp `updated`."""
        f = {k: v for k, v in f.items() if k in ITEM_COLS}
        if not f:
            return
        f["updated"] = time.time()
        cols = ", ".join(f"{k}=?" for k in f)
        self.x(f"UPDATE items SET {cols} WHERE key=?", (*f.values(), key))

    def delete_item(self, key):
        """Remove an item (its releases/history stay until prune())."""
        with self.lock:
            self.x("DELETE FROM items WHERE key=?", (key,))

    def get_item(self, key):
        """One item as a dict, or None."""
        r = self.q("SELECT * FROM items WHERE key=?", (key,))
        return r[0] if r else None

    def reset_stale(self):
        """After a restart: files that were being worked on (or waiting in line) and have an open job in the journal are put
        back in line to be RESUMED (status 'queued'); any other file left 'running'/'queued' goes back to 'wanted'.
        Returns the list of resumable jobs, oldest first (see jobs_open)."""
        open_ = self.jobs_open()
        keep = {(j["kind"], j["item_key"]) for j in open_}
        keys = {k for _, k in keep}
        for r in self.q("SELECT key, status FROM items WHERE status IN ('queued','running')"):
            if r["key"] in keys:
                self.x("UPDATE items SET status='queued' WHERE key=?", (r["key"],))      # step/progress kept: the resume summary reads them
            else:
                self.x("UPDATE items SET status='wanted', step='', progress=0 WHERE key=?", (r["key"],))
        return open_

    # ---- job journal: what was running / waiting, so that a restart can carry on
    def job_add(self, kind, key):
        """Write a job down (once: asking again keeps its place in line)."""
        self.x("INSERT OR IGNORE INTO jobs(kind,item_key,state,ts) VALUES(?,?,'queued',?)", (kind, key, time.time()))

    def job_state(self, kind, key, state):
        """'queued' (waiting) or 'running' (a worker took it)."""
        self.x("UPDATE jobs SET state=?, ts=? WHERE kind=? AND item_key=?", (state, time.time(), kind, key))

    def job_done(self, kind, key):
        """The job ended (whatever the result): it is no longer to be resumed."""
        self.x("DELETE FROM jobs WHERE kind=? AND item_key=?", (kind, key))

    def jobs_open(self):
        """Jobs written down and not finished, in the order they were asked: those that were running first."""
        return self.q("SELECT * FROM jobs ORDER BY (state='running') DESC, seq")

    # ---- small key/value store (queue priorities, pause...)
    def kv_get(self, k, default=None):
        """A stored value (any JSON), or the default."""
        r = self.q("SELECT v FROM kv WHERE k=?", (k,))
        if not r:
            return default
        try:
            return json.loads(r[0]["v"])
        except (TypeError, ValueError):
            return default

    def kv_set(self, k, v):
        """Store a JSON-able value."""
        self.x("INSERT OR REPLACE INTO kv(k,v) VALUES(?,?)", (k, json.dumps(v)))

    def list_items(self):
        """Every item, sorted by title."""
        return self.q("SELECT * FROM items ORDER BY title COLLATE NOCASE")

    def due_items(self, recheck_before):
        """Files to look at: not busy/skipped/failed, and never checked or checked before `recheck_before`."""
        return self.q("SELECT * FROM items WHERE status NOT IN ('queued','running','awaiting_approval','skipped','failed') "
                      "AND COALESCE(checked,0) < ?", (recheck_before,))

    def prune(self, log_days=14, keep_logs=20000):
        """Logs and old attempts grow forever otherwise (every call is logged)."""
        self.x("DELETE FROM logs WHERE ts < ? OR id < (SELECT COALESCE(MAX(id),0) - ? FROM logs)",
               (time.time() - log_days * 86400, keep_logs))
        self.x("DELETE FROM attempts WHERE item_key NOT IN (SELECT key FROM items)")
        self.x("DELETE FROM history WHERE item_key NOT IN (SELECT key FROM items)")
        self.x("DELETE FROM releases WHERE item_key NOT IN (SELECT key FROM items)")
        self.x("DELETE FROM changes WHERE outcome='failed' AND id < (SELECT COALESCE(MAX(id),0) - 5000 FROM changes)")

    def counts(self):
        """Number of items per status."""
        return {r["status"]: r["n"] for r in self.q("SELECT status, COUNT(*) n FROM items GROUP BY status")}

    # ---- history: when each file was checked / modified, and what was found
    # --- every download Audiograft starts is written down, so leftovers can always be found and removed ---
    def dl_add(self, client, dl_id, item_key, title, size_gb=0, guid=None):
        """Write down a download Audiograft just started (client, id, which item asked for it). The janitor uses this list."""
        self.x("INSERT OR REPLACE INTO downloads(ref,client,dl_id,item_key,title,root,size_gb,started,released,guid) VALUES(?,?,?,?,?,?,?,?,NULL,?)",
               (f"{client}:{dl_id}", client, str(dl_id), item_key, (title or "")[:200], "", size_gb or 0, time.time(), guid))

    def dl_root(self, client, dl_id, root):
        """Remember the folder/file where a finished download sits on disk, so leftovers can be found even if the client forgot the job."""
        self.x("UPDATE downloads SET root=? WHERE ref=?", (root or "", f"{client}:{dl_id}"))

    def dl_release(self, client, dl_id):
        """Mark a download as no longer needed (it was removed from the client)."""
        self.x("UPDATE downloads SET released=? WHERE ref=?", (time.time(), f"{client}:{dl_id}"))

    def add_source(self, item_key, title, release, indexer, protocol, size_gb, gives, outcome, note=""):
        """Long-term memory: which release gave what (never the file itself)."""
        self.x("INSERT INTO sources_used(item_key,title,ts,release,indexer,protocol,size_gb,gives,outcome,note) VALUES(?,?,?,?,?,?,?,?,?,?)",
               (item_key, title, time.time(), release, indexer, protocol, size_gb, json.dumps(gives), outcome, note[:300]))

    # ---- the History page: what was done to each file (see finalize / process.run_guarded)
    CHANGE_COLS = ("size_before", "size_after", "score_before", "score_after", "video_before", "video_after",
                   "audio_before", "audio_after", "added", "removed", "sources", "note")

    def add_change(self, item_key, outcome, **f):
        """Write one line of the History: outcome 'applied' (file improved), 'failed' (error or refused plan) or 'nothing'
        (checked, nothing better / nothing suitable). Lists are stored as JSON. For 'nothing' only the latest line of a
        file is kept (a file is checked many times)."""
        it = self.get_item(item_key) or {}
        vals = {k: (json.dumps(v) if isinstance(v, (list, dict)) else v) for k, v in f.items() if k in self.CHANGE_COLS}
        if outcome == "nothing":
            self.x("DELETE FROM changes WHERE item_key=? AND outcome='nothing'", (item_key,))
        cols = ["item_key", "title", "app", "ts", "outcome", *vals]
        self.x(f"INSERT INTO changes({','.join(cols)}) VALUES({','.join('?' * len(cols))})",
               (item_key, it.get("title") or f.get("title") or item_key, it.get("app"), time.time(), outcome, *vals.values()))

    def changes(self, outcome, q="", limit=30, offset=0):
        """History lines of one outcome, newest first, optionally filtered by a part of the title. -> (total, rows)."""
        where, args = "outcome=?", [outcome]
        if q:
            where += " AND title LIKE ?"
            args.append(f"%{q}%")
        total = self.q(f"SELECT COUNT(*) n FROM changes WHERE {where}", args)[0]["n"]
        rows = self.q(f"SELECT * FROM changes WHERE {where} ORDER BY ts DESC LIMIT ? OFFSET ?", [*args, limit, offset])
        for r in rows:
            for k in ("audio_before", "audio_after", "added", "removed", "sources"):
                try:
                    r[k] = json.loads(r[k]) if r.get(k) else []
                except (TypeError, ValueError):
                    r[k] = []
        return total, rows

    def change_counts(self):
        """Number of History lines per outcome."""
        return {r["outcome"]: r["n"] for r in self.q("SELECT outcome, COUNT(*) n FROM changes GROUP BY outcome")}

    def backfill_changes(self):
        """Once: build History lines from the older journal (history table), so the page is not empty after the update."""
        if self.kv_get("changes_backfilled"):
            return
        import re
        have = {r["item_key"] for r in self.q("SELECT DISTINCT item_key FROM changes WHERE outcome='applied'")}
        for h in self.q("SELECT h.item_key, h.ts, h.event, h.detail, i.title, i.app FROM history h JOIN items i ON i.key=h.item_key "
                        "WHERE h.event IN ('modified','failed','download_failed') ORDER BY h.ts"):
            d = h["detail"] or ""
            if h["event"] == "modified":
                m = re.search(r"score (-?\d+) -> (-?\d+)", d)
                self.x("INSERT INTO changes(item_key,title,app,ts,outcome,score_before,score_after,note) VALUES(?,?,?,?,?,?,?,?)",
                       (h["item_key"], h["title"], h["app"], h["ts"], "applied", int(m.group(1)) if m else None,
                        int(m.group(2)) if m else None, d.split(" | score")[0][:300]))
            else:
                self.x("INSERT INTO changes(item_key,title,app,ts,outcome,note) VALUES(?,?,?,?,?,?)",
                       (h["item_key"], h["title"], h["app"], h["ts"], "failed", d[:300]))
        for i in self.q("SELECT key,title,app,checked,note FROM items WHERE status='up_to_date' AND checked>0"):
            self.x("INSERT INTO changes(item_key,title,app,ts,outcome,note) VALUES(?,?,?,?,?,?)",
                   (i["key"], i["title"], i["app"], i["checked"], "nothing", (i["note"] or "")[:300]))
        self.kv_set("changes_backfilled", True)

    def dl_find(self, item_key, guid):
        """The newest download still needed that was started for this file and this release (to pick it up again after a restart)."""
        r = self.q("SELECT * FROM downloads WHERE item_key=? AND guid=? AND released IS NULL ORDER BY started DESC LIMIT 1",
                   (item_key, guid))
        return r[0] if r else None

    def dl_rows(self):
        """Every written-down download."""
        return self.q("SELECT * FROM downloads")

    def dl_forget(self, ref):
        """Drop a written-down download for good (its files are gone)."""
        self.x("DELETE FROM downloads WHERE ref=?", (ref,))

    def add_history(self, key, event, detail=""):
        """Append an event to the permanent history of an item (checked, replaced, failed, sources used...)."""
        self.x("INSERT INTO history(item_key,ts,event,detail) VALUES(?,?,?,?)", (key, time.time(), event, detail))

    def recent_history(self, n=14):
        """The latest events of all items, newest first (the Journal)."""
        return self.q("SELECT h.ts, h.event, h.detail, h.item_key, i.title, i.app FROM history h "
                      "LEFT JOIN items i ON i.key=h.item_key ORDER BY h.id DESC LIMIT ?", (n,))

    def history_stats(self, since):
        """Count of events per type since a given time (the 24 h figures)."""
        return {r["event"]: r["n"] for r in self.q(
            "SELECT event, COUNT(*) n FROM history WHERE ts>? GROUP BY event", (since,))}

    def history(self, key, limit=60):
        """History of one item, newest first."""
        return self.q("SELECT ts,event,detail FROM history WHERE item_key=? ORDER BY id DESC LIMIT ?", (key, limit))

    # ---- logs
    def log(self, key, level, msg):
        """Write a message to the Python log and to the logs table (shown in the Log page)."""
        getattr(log, level if level in ("info", "warning", "error") else "info")("[%s] %s", key or "-", msg)
        self.x("INSERT INTO logs(ts,item_key,level,msg) VALUES(?,?,?,?)", (time.time(), key, level, msg))

    def logs(self, key=None, after=0, limit=400):
        """Log lines, newest first; optionally only one item's, or only those after a given id."""
        if key:
            rows = self.q("SELECT * FROM logs WHERE id>? AND item_key=? ORDER BY id DESC LIMIT ?", (after, key, limit))
        else:
            rows = self.q("SELECT * FROM logs WHERE id>? ORDER BY id DESC LIMIT ?", (after, limit))
        return list(reversed(rows))

    def recent_logs(self, n=8):
        """The latest general (not item-specific) log lines, oldest first."""
        return list(reversed(self.q("SELECT * FROM logs WHERE item_key IS NULL OR item_key='' ORDER BY id DESC LIMIT ?", (n,))))

    # ---- releases (the "release database")
    def save_release(self, item_key, rel):
        """Store or refresh one release seen online for an item (only the fields needed to download it later are kept in `raw`)."""
        now = time.time()
        raw = {k: rel.get(k) for k in ("downloadUrl", "magnetUrl", "infoHash", "indexerId", "guid",
                                        "languages", "customFormats", "fullSeason", "prowlarr")}
        with self.lock:
            old = self.q("SELECT guid FROM releases WHERE item_key=? AND guid=?", (item_key, rel["guid"]))
            if old:
                self.x("UPDATE releases SET last_seen=?, seeders=?, cf_score=?, raw=? WHERE item_key=? AND guid=?",
                       (now, rel.get("seeders") or 0, rel.get("customFormatScore") or 0, json.dumps(raw),
                        item_key, rel["guid"]))
            else:
                self.x("INSERT INTO releases(item_key,guid,title,indexer,protocol,size,seeders,cf_score,"
                       "first_seen,last_seen,raw) VALUES(?,?,?,?,?,?,?,?,?,?,?)",
                       (item_key, rel["guid"], rel.get("title"), rel.get("indexer"), rel.get("protocol"),
                        rel.get("size") or 0, rel.get("seeders") or 0, rel.get("customFormatScore") or 0,
                        now, now, json.dumps(raw)))

    def set_release_info(self, item_key, guid, info, probed=None, status=None):
        """Attach the measured content (video/audio tracks) of a release, and how deeply it was checked (`probed`)."""
        sets, args = ["info=?"], [json.dumps(info)]
        if probed is not None:
            sets.append("probed=?"); args.append(int(probed))
        if status:
            sets.append("status=?"); args.append(status)
        self.x(f"UPDATE releases SET {', '.join(sets)} WHERE item_key=? AND guid=?", (*args, item_key, guid))

    def mark_release(self, item_key, guid, status):
        """Set a release's status (for example 'failed': never proposed again for this item)."""
        self.x("UPDATE releases SET status=? WHERE item_key=? AND guid=?", (status, item_key, guid))

    def unfail_releases(self, item_key):
        """Give the versions that failed for this file another chance (the 'start again from zero' button)."""
        self.x("UPDATE releases SET status='seen' WHERE item_key=? AND status='failed'", (item_key,))

    def list_releases(self, item_key):
        """Releases seen for an item, best Radarr/Sonarr score first."""
        return self.q("SELECT * FROM releases WHERE item_key=? ORDER BY cf_score DESC, seeders DESC", (item_key,))

    # ---- attempts
    def add_attempt(self, item_key, guid, title, result, reason=""):
        """Remember that a release was tried for an item, and the outcome."""
        self.x("INSERT INTO attempts(item_key,guid,title,result,reason,ts) VALUES(?,?,?,?,?,?)",
               (item_key, guid, title, result, reason, time.time()))

    def tried_guids(self, item_key):
        """Ids of the releases already tried (and failed or rejected) for an item."""
        return {r["guid"] for r in self.q("SELECT guid FROM attempts WHERE item_key=?", (item_key,))}

    def clear_attempts(self, item_key):
        """Forget the attempts of an item (when you press Search again)."""
        self.x("DELETE FROM attempts WHERE item_key=?", (item_key,))

    # ---- backups
    def add_backup(self, path):
        """Remember a safety copy of an original file, so old ones can be deleted after N days."""
        self.x("INSERT OR REPLACE INTO backups(path,ts) VALUES(?,?)", (path, time.time()))

    def old_backups(self, days):
        """Paths of backups older than N days."""
        return [r["path"] for r in self.q("SELECT path FROM backups WHERE ts<?", (time.time() - days * 86400,))]

    def del_backup(self, path):
        """Forget a backup (it was deleted or restored)."""
        self.x("DELETE FROM backups WHERE path=?", (path,))
