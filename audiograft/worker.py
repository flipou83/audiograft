"""Background workers (several searches may run together: setting "concurrency") plus a tiny scheduler."""
import json
import queue
import threading
import time

from . import fixes, janitor, media, pipeline, preflight, tools

JOB_KINDS = ("process", "finalize")      # the jobs that are written down (db table `jobs`) so that a restart can resume them


class Worker:
    """Runs the jobs. Search threads (as many as the setting 'concurrency') handle 'process' jobs; one main thread handles
    everything else (replacing an approved file, inventory, checks) so it never waits behind a search. A scheduler thread
    feeds the queue, and starts the disk janitor.
    """
    next_keys, next_total = (), 0
    _pinned = ()                 # class defaults: also valid for a Worker made without __init__ (tests)
    _paused = False
    last_scan = 0.0
    last_janitor = 0.0
    janitored = False

    def __init__(self, ctx):
        self.ctx = ctx
        db = ctx.db
        # What the previous run did not finish (see db.reset_stale): carried on once the start-up checks and the
        # inventory are done (see _resume). The queue order, the "search this first" list and the pause are kept too.
        self.resume_jobs = db.jobs_open()
        self.resumed = not self.resume_jobs
        self.startup_swept = threading.Event()     # set when the first disk cleanup (which also repairs interrupted swaps) is over
        self._pinned = list(db.kv_get("pinned", []) or [])
        self._paused = bool(db.kv_get("paused", False))
        self.q = queue.Queue()               # searches (kind 'process'): limited by the setting "concurrency"
        self.q2 = queue.Queue()              # everything else (replace a file, scan, checks...): its own thread, never behind a search
        self.running = set()                 # jobs running right now (several 'process' jobs may run together)
        self.queued = set()
        self.heavy = threading.Lock()        # scan / replace / tools / housekeeping never run at the same time as each other
        self.lock = threading.Lock()
        self.last_scan = 0.0
        self.next_keys, self.next_total = [], 0
        self.cycle_total = 0
        self.last_tools = 0.0
        self.last_house = 0.0
        for n in range(8):
            threading.Thread(target=self._loop, args=(n,), daemon=True, name=f"worker{n}").start()
        threading.Thread(target=self._loop, args=(-1,), daemon=True, name="worker-main").start()
        threading.Thread(target=self._scheduler, daemon=True, name="scheduler").start()

    # -------------------------------------------------------------- state that survives a restart
    @property
    def pinned(self):
        """Files you asked to search first (kept across restarts)."""
        return self._pinned

    @pinned.setter
    def pinned(self, v):
        v = list(v)
        if v != list(self._pinned):
            self._pinned = v
            self._keep("pinned", v)

    @property
    def paused(self):
        """True while you paused the work (kept across restarts, so a paused program stays paused)."""
        return self._paused

    @paused.setter
    def paused(self, v):
        v = bool(v)
        if v != self._paused:
            self._paused = v
            self._keep("paused", v)

    def _keep(self, k, v):
        """Write one piece of state down; a failure must never stop the work."""
        try:
            self.ctx.db.kv_set(k, v)
        except Exception:  # noqa: BLE001
            pass

    # -------------------------------------------------------------- public
    def _janitor_busy(self):
        """True while a disk-cleanup sweep is running."""
        t = getattr(self, "_janitor_thread", None)
        return bool(t and t.is_alive())

    def _janitor(self, startup):
        """Run one disk-cleanup sweep (startup=True only for the first one after a restart)."""
        try:
            janitor.sweep(self.ctx, startup=startup)
        except Exception as e:  # noqa: BLE001
            self.ctx.log(None, f"disk cleanup failed: {e}", "warning")
        finally:
            if startup:
                self.startup_swept.set()      # the interrupted swaps are repaired: interrupted jobs may be resumed

    def submit(self, kind, key=None):
        """Put a job in line (ignored if the same job is already waiting or running). Returns True if it was added."""
        with self.lock:
            tag = (kind, key)
            if tag in self.queued or tag in self.running:
                return False
            self.queued.add(tag)
        if key and kind in ("process", "finalize"):
            self.ctx.db.job_add(kind, key)                  # written down: a restart resumes it
            self.ctx.db.update_item(key, status="queued", step="Waiting in line" if kind == "process" else "Starting…", progress=0)
        (self.q if kind == "process" else self.q2).put(tag)
        return True

    def status(self):
        """Snapshot for the web page: running jobs, queue size, next files, pinned files."""
        with self.lock:
            run = sorted(self.running, key=str)
        return {"paused": self.paused, "current": list(run[0]) if run else None, "running": [list(r) for r in run],
                "queued": len(self.queued), "round_total": self.cycle_total,
                "concurrency": self.concurrency(), "feeder": getattr(self, "feeder", None),
                "next": list(self.next_keys), "next_total": self.next_total, "pinned": list(self.pinned)}

    @property
    def current(self):
        """The job running now (one of them, if several run together)."""
        with self.lock:
            return next(iter(self.running), None)

    @current.setter
    def current(self, tag):            # kept for compatibility: one running job
        """The job running now (one of them, if several run together)."""
        with self.lock:
            self.running = {tuple(tag)} if tag else set()

    def concurrency(self):
        """How many searches may run at once (1 to 8, from the settings)."""
        try:
            return max(1, min(8, int(self.ctx.cfg().get("concurrency") or 1)))
        except (TypeError, ValueError):
            return 1

    # -------------------------------------------------------------- internals
    def _loop(self, n):
        """n >= 0: a search thread (only as many as the setting allows). n == -1: the main thread, which does the rest
        (replacing a file you approved, inventory, checks): it never waits behind a search and works even when paused."""
        main = n < 0
        q = self.q2 if main else self.q
        while True:
            while not main and (n >= self.concurrency() or self.paused):      # extra threads sleep until the setting allows them
                time.sleep(1)
            try:
                tag = q.get(timeout=2)
            except queue.Empty:
                continue
            while not main and (self.paused or n >= self.concurrency()):
                time.sleep(1)
            kind, key = tag
            while kind == "process" and self._scan_pending():       # inventory first: read both libraries completely
                time.sleep(2)
            if kind != "process":
                self.heavy.acquire()
            with self.lock:
                self.queued.discard(tag)
                self.running.add(tag)
            if kind in JOB_KINDS and key:
                self._job(kind, key, "running")
            try:
                if kind == "preflight":
                    if preflight.run(self.ctx):
                        self.submit("scan")                         # the inventory starts only when everything answers
                        self.last_scan = time.time()
                elif kind == "scan":
                    if self.ctx.preflight.get("state") != "ok" and not preflight.run(self.ctx):
                        self.ctx.log(None, "The scan did not start: fix the failed start-up checks first", "error")
                        continue
                    pipeline.scan(self.ctx)
                    self.last_scan = time.time()
                    self._after_scan()
                elif kind == "process":
                    pipeline.run_guarded(self.ctx, key, pipeline.process_item)
                elif kind == "finalize":
                    pipeline.run_guarded(self.ctx, key, pipeline.finalize)
                elif kind == "tools":
                    for m in tools.update_all():
                        self.ctx.log(None, m)
                    self.last_tools = time.time()
                elif kind == "house":
                    pipeline.housekeeping(self.ctx)
            except Exception as e:  # noqa: BLE001
                self.ctx.log(key, f"{kind} failed: {e}", "error")
            finally:
                with self.lock:
                    self.running.discard(tag)
                if kind in JOB_KINDS and key:
                    self._job(kind, key, None)             # finished (well or not): nothing to resume
                if kind != "process":
                    self.heavy.release()

    def _job(self, kind, key, state):
        """Update the job journal: state 'running', or None when the job ended. Never raises."""
        try:
            if state:
                self.ctx.db.job_state(kind, key, state)
            else:
                self.ctx.db.job_done(kind, key)
        except Exception:  # noqa: BLE001
            pass

    def _ready_to_resume(self):
        """True when interrupted jobs may restart: the first disk cleanup (swap repair) is over, the start-up checks passed
        and the inventory is finished (searches never run on a half-read library)."""
        return (not self.resumed and self.startup_swept.is_set() and self.ctx.preflight.get("state") == "ok"
                and self.last_scan > 0 and not self._scan_pending())

    def _resume(self):
        """Carry on with what the previous run was doing, in the same order (the ones that were running first), and write
        a summary: in the log, in the journal and on the Library page (ctx.resume)."""
        ctx, db = self.ctx, self.ctx.db
        jobs, self.resume_jobs, self.resumed = self.resume_jobs, [], True
        items, n_p, n_f = [], 0, 0
        for j in jobs:
            it = db.get_item(j["item_key"])
            if not it or (j["kind"] == "finalize" and not it.get("plan")):
                db.job_done(j["kind"], j["item_key"])          # the file left the library, or there is nothing to apply any more
                continue
            was = it.get("step") or ""
            pct = it.get("progress") or 0
            if self.submit(j["kind"], j["item_key"]):
                if j["kind"] == "process":
                    n_p += 1
                else:
                    n_f += 1
                db.update_item(j["item_key"], step="Resuming after the restart")
                db.add_history(j["item_key"], "resumed", f"after a restart; it was at: {was or 'waiting in line'}"[:200])
                items.append({"key": j["item_key"], "title": it["title"], "kind": j["kind"], "was": was, "pct": round(pct),
                              "running": j["state"] == "running"})
        keys = {i["key"] for i in items}
        n_dl = sum(1 for r in db.dl_rows() if not r["released"] and r["item_key"] in keys)
        if not items:
            return
        text = (f"Restart detected: resuming {n_p} search(es)" + (f" and {n_f} replacement(s)" if n_f else "")
                + (f"; {n_dl} download(s) already under way will be picked up again" if n_dl else ""))
        ctx.resume = {"t": time.time(), "searches": n_p, "replacements": n_f, "downloads": n_dl, "items": items[:30]}
        ctx.log(None, text)
        for i in items[:8]:
            ctx.log(i["key"], "Resumed after the restart. It was at: " + (i["was"] or "waiting in line")
                    + (f" ({i['pct']} %)" if i["pct"] else ""))
        db.add_history(None, "resume", text)

    def _auto_retry(self, cfg):
        """Problems that can go away by themselves (a service was off, the disk was full, a file moved) are tried again
        later, up to fixes.MAX_AUTO times, waiting longer each time. Only when automatic search is on and allowed to run."""
        if not cfg["auto_search"] or not cfg.get("search_confirmed") or self.paused:
            return
        if self.ctx.preflight.get("state") != "ok" or self.last_scan <= 0 or self._scan_pending():
            return
        now, started = time.time(), 0
        for it in self.ctx.db.q("SELECT * FROM items WHERE status IN ('failed','no_source') ORDER BY updated"):
            at = fixes.next_try(it, now)
            if at is None or at > now:
                continue
            tries = (it.get("fail_count") or 0) + 1
            self.ctx.db.update_item(it["key"], fail_count=tries)
            self.ctx.db.add_history(it["key"], "auto_retry", f"try {tries} of {fixes.MAX_AUTO}, by itself")
            self.ctx.log(it["key"], f"Trying again by itself (try {tries} of {fixes.MAX_AUTO}): {it.get('note', '')[:120]}")
            self.submit("process", it["key"])
            started += 1
            if started >= max(1, self.concurrency()):          # never flood the queue
                break

    def due_items(self):
        """Files to look at in this round: never checked, or last checked more than `recheck_days` ago.
        Files already checked recently are left alone"""
        cfg = self.ctx.cfg()
        now = time.time()
        recheck = now - cfg.get("recheck_days", 30) * 86400
        todo = self.ctx.db.due_items(recheck)
        todo.sort(key=lambda i: (self._order_key(cfg.get("search_order", "oldest"), i), i["checked"] or 0))
        todo = self._cluster_seasons(todo)
        if self.pinned:                                       # "search this one first" always wins over the chosen order
            rank = {k: n for n, k in enumerate(self.pinned)}
            todo.sort(key=lambda i: rank.get(i["key"], len(rank)))      # stable: the rest keeps its order
        return todo

    @staticmethod
    def _cluster_seasons(todo):
        """Keep the chosen order, but once an episode is picked its season-mates follow right after it: they share
        ONE Prowlarr search for the season (see search.prowlarr_releases)."""
        seasons, first = {}, []
        for i in todo:
            k = (i.get("series_id"), i.get("season")) if i.get("app") == "sonarr" and i.get("season") is not None else None
            if k is None:
                first.append((None, i))
            elif k not in seasons:
                seasons[k] = [i]
                first.append((k, None))
            else:
                seasons[k].append(i)
        out = []
        for k, i in first:
            out.extend(seasons[k] if k else [i])
        return out

    @staticmethod
    def _order_key(mode, i):
        """Sort key for the automatic search: smaller = earlier. The library inventory (database) decides the order."""
        try:
            cur = json.loads(i["current"]) if i.get("current") else {}
        except (TypeError, ValueError):
            cur = {}
        v, aud = (cur.get("video") or {}), (cur.get("audio") or [])
        if mode == "lowest_score":
            sc = i.get("arr_score")
            return (sc is None, sc if sc is not None else 0)
        if mode == "worst_video":
            rank = {"av1": 3, "hevc": 2, "h265": 2, "vp9": 1}
            return (rank.get((v.get("codec") or "").lower(), 0), v.get("kbps") or 0)
        if mode == "lossy_only":
            return (any(t.get("cls") in media.LOSSLESS for t in aud), 0)
        if mode == "one_language":
            return (len({t.get("lang") for t in aud}), 0)
        if mode == "biggest":
            return (-(i.get("size") or 0), 0)
        return (0, 0)

    def _after_scan(self):
        """The inventory is done. The searches then start by themselves (see the scheduler), one slot at a time, in the
        order chosen in the settings, so every file keeps its status until its turn."""
        if self.ctx.cfg()["auto_search"]:
            todo = self.due_items()
            self.cycle_total = len(todo)
            self.ctx.log(None, f"Inventory finished. Automatic search will go through {len(todo)} files, "
                               f"order: {self.ctx.cfg().get('search_order', 'oldest')}")

    def _feed(self, cfg):
        """Keep every allowed slot busy with the next file. Returns a sentence saying why nothing starts (shown on the page)."""
        try:
            nxt = self.due_items() if self.last_scan > 0 and not self._scan_pending() else []
            self.next_keys, self.next_total = [i["key"] for i in nxt[:8]], len(nxt)
        except Exception:  # noqa: BLE001
            pass
        if not cfg["auto_search"]:
            return {"why": "off", "text": "Automatic search is off"}
        if not cfg.get("search_confirmed"):
            return {"why": "unconfirmed", "text": "Waiting for you to press Start searching"}
        if self.paused:
            return {"why": "paused", "text": "Paused"}
        if self.last_scan <= 0:
            return {"why": "noscan", "text": "Waiting for the first inventory of your libraries"}
        if self.ctx.preflight.get("state") != "ok":
            return {"why": "preflight", "text": "The start-up checks have not passed yet"}
        if self._scan_pending():
            return {"why": "scan", "text": "The inventory is running: searches start right after it"}
        with self.lock:
            pending = sum(1 for k, _ in list(self.running) + list(self.queued) if k in ("process", "finalize", "scan"))
        free = self.concurrency() - pending
        due = self.due_items()
        if self.pinned:
            self.pinned = [k for k in self.pinned if any(i["key"] == k for i in due)]
        if free <= 0:
            return {"why": "busy", "text": "Searching", "due": len(due)}
        if not due:
            return {"why": "done", "text": f"Nothing left to check: every file was checked in the last {cfg.get('recheck_days', 30)} days", "due": 0}
        for i in due[:free]:                                  # keep every allowed slot busy, in the chosen order
            self.cycle_total = max(self.cycle_total, 1)
            self.ctx.log(None, f"Automatic search: next file is {i['title']}")
            self.submit("process", i["key"])
        return {"why": "started", "text": "Searching", "due": len(due)}

    def _scan_pending(self):
        """True while an inventory is running or waiting: searches wait for it."""
        with self.lock:
            return any(k == "scan" for k, _ in self.running) or any(k == "scan" for k, _ in self.queued)

    def idle(self):
        """True when nothing runs and nothing waits."""
        with self.lock:
            return not self.running and not self.queued

    def busy_with_round(self):
        """True while searches or replacements are running or waiting."""
        with self.lock:
            return any(k in ("process", "finalize") for k, _ in self.running) or any(
                k in ("process", "finalize") for k, _ in self.queued)

    def _scheduler(self):
        """Every few seconds: start the checks and inventory, feed the search queue, run auto-updates and the disk janitor."""
        while True:
            time.sleep(4)
            try:
                cfg = self.ctx.cfg()
                now = time.time()
                iv = cfg["scan_interval_minutes"]
                if iv and now - self.last_scan > iv * 60 and not self.busy_with_round():
                    self.last_scan = now
                    self.submit("scan")
                pf = self.ctx.preflight
                if pf.get("state") == "pending" and self.last_scan == 0:        # first thing after a start: the checks
                    pf["state"] = "queued"
                    self.submit("preflight")
                elif pf.get("state") == "failed" and now - (pf.get("finished") or now) > 60:
                    self.submit("preflight")                                   # try again every minute until all is well
                if self._ready_to_resume():
                    self._resume()
                self._auto_retry(cfg)
                self.feeder = self._feed(cfg)
                if cfg["tools"]["auto_update"] and now - self.last_tools > 86400:
                    self.last_tools = now
                    self.submit("tools")
                if now - self.last_janitor > 300 and not self._janitor_busy():
                    self.last_janitor = now
                    first, self.janitored = not self.janitored, True
                    self._janitor_thread = threading.Thread(target=self._janitor, args=(first,), daemon=True, name="janitor")
                    self._janitor_thread.start()
                if now - self.last_house > 3600:
                    self.last_house = now
                    self.submit("house")
            except Exception as e:  # noqa: BLE001
                self.ctx.log(None, f"scheduler: {e}", "error")
