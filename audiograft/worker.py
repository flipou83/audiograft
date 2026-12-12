"""Background workers (several searches may run together: setting "concurrency") plus a tiny scheduler."""
import queue
import threading
import time

from . import pipeline, tools


class Worker:
    def __init__(self, ctx):
        self.ctx = ctx
        self.q = queue.Queue()
        self.paused = False
        self.running = set()                 # jobs running right now (several 'process' jobs may run together)
        self.queued = set()
        self.heavy = threading.Lock()        # scan / replace / tools / housekeeping never run at the same time as each other
        self.lock = threading.Lock()
        self.last_scan = 0.0
        self.cycle_total = 0
        self.last_tools = 0.0
        self.last_house = 0.0
        for n in range(8):
            threading.Thread(target=self._loop, args=(n,), daemon=True, name=f"worker{n}").start()
        threading.Thread(target=self._scheduler, daemon=True, name="scheduler").start()

    # -------------------------------------------------------------- public
    def submit(self, kind, key=None):
        with self.lock:
            tag = (kind, key)
            if tag in self.queued or tag in self.running:
                return False
            self.queued.add(tag)
        if key and kind in ("process", "finalize"):
            self.ctx.db.update_item(key, status="queued", step="Waiting in line", progress=0)
        self.q.put(tag)
        return True

    def status(self):
        with self.lock:
            run = sorted(self.running, key=str)
        return {"paused": self.paused, "current": list(run[0]) if run else None, "running": [list(r) for r in run],
                "queued": len(self.queued), "round_total": self.cycle_total,
                "concurrency": self.concurrency()}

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
        while True:
            while n >= self.concurrency() or self.paused:      # extra threads sleep until the setting allows them
                time.sleep(1)
            try:
                tag = self.q.get(timeout=2)
            except queue.Empty:
                continue
            while self.paused or n >= self.concurrency():
                time.sleep(1)
            kind, key = tag
            if kind != "process":
                self.heavy.acquire()
            with self.lock:
                self.queued.discard(tag)
                self.running.add(tag)
            try:
                if kind == "scan":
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
        todo = []
        for i in self.ctx.db.list_items():
            st, chk = i["status"], i["checked"] or 0
            if st in ("queued", "running", "awaiting_approval", "skipped", "failed"):
                continue
            if chk < recheck:
                todo.append(i)
        todo.sort(key=lambda i: i["checked"] or 0)          # never checked first, then the oldest checks
        return todo

    def _after_scan(self):
        cfg = self.ctx.cfg()
        if not cfg["auto_search"]:
            return
        todo = self.due_items()
        limit = cfg.get("max_items_per_run") or 0           # 0 = the whole library
        if limit:
            todo = todo[:limit]
        self.cycle_total = len(todo)
        if todo:
            self.ctx.log(None, f"Round started: {len(todo)} files to check (the next scan waits until they are all done)")
        for i in todo:
            self.submit("process", i["key"])

    def idle(self):
        with self.lock:
            return not self.running and not self.queued

    def busy_with_round(self):
        with self.lock:
            return any(k in ("process", "finalize") for k, _ in self.running) or any(
                k in ("process", "finalize") for k, _ in self.queued)

    def _scheduler(self):
        while True:
            time.sleep(10)
            try:
                cfg = self.ctx.cfg()
                now = time.time()
                iv = cfg["scan_interval_minutes"]
                if iv and now - self.last_scan > iv * 60 and not self.busy_with_round():
                    self.last_scan = now
                    self.submit("scan")
                if cfg["auto_search"] and not self.paused:
                    with self.lock:
                        pending = sum(1 for k, _ in list(self.running) + list(self.queued) if k in ("process", "finalize", "scan"))
                    free = self.concurrency() - pending
                    if free > 0:                                  # keep every allowed slot busy, oldest check first
                        for i in self.due_items()[:free]:
                            self.cycle_total = max(self.cycle_total, 1)
                            self.ctx.log(None, f"Automatic search: next file is {i['title']}")
                            self.submit("process", i["key"])
                if cfg["tools"]["auto_update"] and now - self.last_tools > 86400:
                    self.last_tools = now
                    self.submit("tools")
                if now - self.last_house > 3600:
                    self.last_house = now
                    self.submit("house")
            except Exception:  # noqa: BLE001
                pass
