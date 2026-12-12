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
CREATE INDEX IF NOT EXISTS history_item ON history(item_key, ts);
CREATE INDEX IF NOT EXISTS logs_item ON logs(item_key, id);
CREATE INDEX IF NOT EXISTS attempts_item ON attempts(item_key);
CREATE INDEX IF NOT EXISTS items_status ON items(status);
CREATE INDEX IF NOT EXISTS releases_item ON releases(item_key);
"""
NEW_ITEM_COLUMNS = {"last_names": "REAL DEFAULT 0", "last_detail": "REAL DEFAULT 0", "last_modified": "REAL DEFAULT 0",
                    "available": "TEXT", "fail_count": "INTEGER DEFAULT 0", "arr_score": "INTEGER", "decision": "TEXT"}


class DB:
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
            self.conn.commit()

    def x(self, sql, args=()):
        with self.lock:
            cur = self.conn.execute(sql, args)
            self.conn.commit()
            return cur

    def _reader(self):
        if self.path == ":memory:":
            return self.conn
        c = getattr(self._local, "conn", None)
        if c is None:
            c = self._local.conn = sqlite3.connect(self.path)
            c.row_factory = sqlite3.Row
        return c

    def q(self, sql, args=()):
        return [dict(r) for r in self._reader().execute(sql, args).fetchall()]

    # ---- items
    def upsert_item(self, key, **f):
        with self.lock:
            if not self.q("SELECT key FROM items WHERE key=?", (key,)):
                self.x("INSERT INTO items(key) VALUES(?)", (key,))
            self.update_item(key, **f)

    def update_item(self, key, **f):
        f = {k: v for k, v in f.items() if k in ITEM_COLS}
        if not f:
            return
        f["updated"] = time.time()
        cols = ", ".join(f"{k}=?" for k in f)
        self.x(f"UPDATE items SET {cols} WHERE key=?", (*f.values(), key))

    def delete_item(self, key):
        with self.lock:
            self.x("DELETE FROM items WHERE key=?", (key,))

    def get_item(self, key):
        r = self.q("SELECT * FROM items WHERE key=?", (key,))
        return r[0] if r else None

    def reset_stale(self):
        """After a restart nothing is running: files left 'running' or 'queued' by the previous run go back to 'wanted'."""
        self.x("UPDATE items SET status='wanted', step='', progress=0 WHERE status IN ('queued','running')")

    def list_items(self):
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

    def counts(self):
        return {r["status"]: r["n"] for r in self.q("SELECT status, COUNT(*) n FROM items GROUP BY status")}

    # ---- history: when each file was checked / modified, and what was found
    def add_history(self, key, event, detail=""):
        self.x("INSERT INTO history(item_key,ts,event,detail) VALUES(?,?,?,?)", (key, time.time(), event, detail))

    def recent_history(self, n=14):
        return self.q("SELECT h.ts, h.event, h.detail, h.item_key, i.title, i.app FROM history h "
                      "LEFT JOIN items i ON i.key=h.item_key ORDER BY h.id DESC LIMIT ?", (n,))

    def history_stats(self, since):
        return {r["event"]: r["n"] for r in self.q(
            "SELECT event, COUNT(*) n FROM history WHERE ts>? GROUP BY event", (since,))}

    def history(self, key, limit=60):
        return self.q("SELECT ts,event,detail FROM history WHERE item_key=? ORDER BY id DESC LIMIT ?", (key, limit))

    # ---- logs
    def log(self, key, level, msg):
        getattr(log, level if level in ("info", "warning", "error") else "info")("[%s] %s", key or "-", msg)
        self.x("INSERT INTO logs(ts,item_key,level,msg) VALUES(?,?,?,?)", (time.time(), key, level, msg))

    def logs(self, key=None, after=0, limit=400):
        if key:
            rows = self.q("SELECT * FROM logs WHERE id>? AND item_key=? ORDER BY id DESC LIMIT ?", (after, key, limit))
        else:
            rows = self.q("SELECT * FROM logs WHERE id>? ORDER BY id DESC LIMIT ?", (after, limit))
        return list(reversed(rows))

    def recent_logs(self, n=8):
        return list(reversed(self.q("SELECT * FROM logs WHERE item_key IS NULL OR item_key='' ORDER BY id DESC LIMIT ?", (n,))))

    # ---- releases (the "release database")
    def save_release(self, item_key, rel):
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
        sets, args = ["info=?"], [json.dumps(info)]
        if probed is not None:
            sets.append("probed=?"); args.append(int(probed))
        if status:
            sets.append("status=?"); args.append(status)
        self.x(f"UPDATE releases SET {', '.join(sets)} WHERE item_key=? AND guid=?", (*args, item_key, guid))

    def mark_release(self, item_key, guid, status):
        self.x("UPDATE releases SET status=? WHERE item_key=? AND guid=?", (status, item_key, guid))

    def list_releases(self, item_key):
        return self.q("SELECT * FROM releases WHERE item_key=? ORDER BY cf_score DESC, seeders DESC", (item_key,))

    # ---- attempts
    def add_attempt(self, item_key, guid, title, result, reason=""):
        self.x("INSERT INTO attempts(item_key,guid,title,result,reason,ts) VALUES(?,?,?,?,?,?)",
               (item_key, guid, title, result, reason, time.time()))

    def tried_guids(self, item_key):
        return {r["guid"] for r in self.q("SELECT guid FROM attempts WHERE item_key=?", (item_key,))}

    def clear_attempts(self, item_key):
        self.x("DELETE FROM attempts WHERE item_key=?", (item_key,))

    # ---- backups
    def add_backup(self, path):
        self.x("INSERT OR REPLACE INTO backups(path,ts) VALUES(?,?)", (path, time.time()))

    def old_backups(self, days):
        return [r["path"] for r in self.q("SELECT path FROM backups WHERE ts<?", (time.time() - days * 86400,))]

    def del_backup(self, path):
        self.x("DELETE FROM backups WHERE path=?", (path,))
