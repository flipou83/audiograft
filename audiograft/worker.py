"""One background worker (jobs run one at a time, in order) plus a tiny scheduler."""
import queue
import threading
import time

from . import pipeline, tools


class Worker:
    def __init__(self, ctx):
        self.ctx = ctx
        self.q = queue.Queue()
        self.paused = False
        self.current = None
        self.queued = set()
        self.lock = threading.Lock()
        self.last_scan = 0.0
        self.cycle_total = 0
        self.last_tools = 0.0
        self.last_house = 0.0
        threading.Thread(target=self._loop, daemon=True, name="worker").start()
        threading.Thread(target=self._scheduler, daemon=True, name="scheduler").start()

    # -------------------------------------------------------------- public
    def submit(self, kind, key=None):
        with self.lock:
            tag = (kind, key)
            if tag in self.queued or tag == self.current:
                return False
            self.queued.add(tag)
        if key and kind in ("process", "finalize"):
            self.ctx.db.update_item(key, status="queued", step="Waiting in line", progress=0)
        self.q.put(tag)
        return True

    def status(self):
        return {"paused": self.paused, "current": list(self.current) if self.current else None,
                "queued": len(self.queued), "round_total": self.cycle_total}

    # -------------------------------------------------------------- internals
    def _loop(self):
        while True:
            tag = self.q.get()
            while self.paused:
                time.sleep(1)
            with self.lock:
                self.queued.discard(tag)
                self.current = tag
            kind, key = tag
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
                    self.current = None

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
            return not self.current and not self.queued

    def busy_with_round(self):
        with self.lock:
            return (self.current and self.current[0] in ("process", "finalize")) or any(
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
                if cfg["auto_search"] and not self.paused and self.idle():
                    due = self.due_items()                       # keep going: one file at a time, oldest check first
                    if due:
                        self.cycle_total = max(self.cycle_total, 1)
                        self.ctx.log(None, f"Automatic search: next file is {due[0]['title']} ({len(due)} left to check)")
                        self.submit("process", due[0]["key"])
                if cfg["tools"]["auto_update"] and now - self.last_tools > 86400:
                    self.last_tools = now
                    self.submit("tools")
                if now - self.last_house > 3600:
                    self.last_house = now
                    self.submit("house")
            except Exception:  # noqa: BLE001
                pass
