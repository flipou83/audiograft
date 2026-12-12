"""Background workers (several searches may run together: setting "concurrency") plus a tiny scheduler."""
import json
import queue
import threading
import time

from . import media, pipeline, preflight, tools


class Worker:
    pinned = ()
    next_keys, next_total = (), 0
    last_scan = 0.0

    def __init__(self, ctx):
        self.ctx = ctx
        self.q = queue.Queue()               # searches (kind 'process'): limited by the setting "concurrency"
        self.q2 = queue.Queue()              # everything else (replace a file, scan, checks...): its own thread, never behind a search
        self.paused = False
        self.running = set()                 # jobs running right now (several 'process' jobs may run together)
        self.queued = set()
        self.heavy = threading.Lock()        # scan / replace / tools / housekeeping never run at the same time as each other
        self.lock = threading.Lock()
        self.last_scan = 0.0
        self.pinned = []                     # files the user asked to search first
        self.next_keys, self.next_total = [], 0
        self.cycle_total = 0
        self.last_tools = 0.0
        self.last_house = 0.0
        for n in range(8):
            threading.Thread(target=self._loop, args=(n,), daemon=True, name=f"worker{n}").start()
        threading.Thread(target=self._loop, args=(-1,), daemon=True, name="worker-main").start()
        threading.Thread(target=self._scheduler, daemon=True, name="scheduler").start()

    # -------------------------------------------------------------- public
    def submit(self, kind, key=None):
        with self.lock:
            tag = (kind, key)
            if tag in self.queued or tag in self.running:
                return False
            self.queued.add(tag)
        if key and kind in ("process", "finalize"):
            self.ctx.db.update_item(key, status="queued", step="Waiting in line" if kind == "process" else "Starting…", progress=0)
        (self.q if kind == "process" else self.q2).put(tag)
        return True

    def status(self):
        with self.lock:
            run = sorted(self.running, key=str)
        return {"paused": self.paused, "current": list(run[0]) if run else None, "running": [list(r) for r in run],
                "queued": len(self.queued), "round_total": self.cycle_total,
                "concurrency": self.concurrency(), "feeder": getattr(self, "feeder", None),
                "next": list(self.next_keys), "next_total": self.next_total, "pinned": list(self.pinned)}

    @property
    def current(self):
        with self.lock:
            return next(iter(self.running), None)

    @current.setter
    def current(self, tag):            # kept for compatibility: one running job
        with self.lock:
            self.running = {tuple(tag)} if tag else set()

    def concurrency(self):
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
                if kind != "process":
                    self.heavy.release()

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
        with self.lock:
            return any(k == "scan" for k, _ in self.running) or any(k == "scan" for k, _ in self.queued)

    def idle(self):
        with self.lock:
            return not self.running and not self.queued

    def busy_with_round(self):
        with self.lock:
            return any(k in ("process", "finalize") for k, _ in self.running) or any(
                k in ("process", "finalize") for k, _ in self.queued)

    def _scheduler(self):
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
                self.feeder = self._feed(cfg)
                if cfg["tools"]["auto_update"] and now - self.last_tools > 86400:
                    self.last_tools = now
                    self.submit("tools")
                if now - self.last_house > 3600:
                    self.last_house = now
                    self.submit("house")
            except Exception as e:  # noqa: BLE001
                self.ctx.log(None, f"scheduler: {e}", "error")
