"""Which HTTP calls are waiting right now (service, address, seconds). Shown on the Library page so a stuck call is visible."""
import threading
import time
from contextlib import contextmanager

_lock = threading.Lock()
_calls = {}
_n = 0


@contextmanager
def track(service, what):
    """Context manager: records that a call to a service is waiting, so a stuck call is visible in the web page."""
    global _n
    with _lock:
        _n += 1
        cid = _n
        _calls[cid] = {"service": service, "what": what, "start": time.time(), "thread": threading.current_thread().name}
    try:
        yield
    finally:
        with _lock:
            _calls.pop(cid, None)


def waiting(min_seconds=3):
    """Calls that have been waiting at least `min_seconds`, longest first."""
    now = time.time()
    with _lock:
        out = [dict(c, seconds=int(now - c["start"])) for c in _calls.values() if now - c["start"] >= min_seconds]
    return sorted(out, key=lambda c: -c["seconds"])


def stacks():
    """Where every thread of the program is right now (to find what is stuck)."""
    import sys
    import traceback
    names = {t.ident: t.name for t in threading.enumerate()}
    return {names.get(i, str(i)): "".join(traceback.format_stack(f)[-6:]) for i, f in sys._current_frames().items()}


def memory():
    """Where the memory goes: the program itself (Python) vs the file cache of the system, which TrueNAS counts as
    the app's RAM but which is given back by itself when something needs it. Values in MB."""
    out = {}
    try:
        out["python"] = int(open("/proc/self/statm").read().split()[1]) * 4096 // 1048576
    except (OSError, ValueError, IndexError):
        pass
    for path in ("/sys/fs/cgroup/memory.stat", "/sys/fs/cgroup/memory/memory.stat"):
        try:
            d = dict(line.split() for line in open(path))
        except (OSError, ValueError):
            continue
        out["program"] = int(d.get("anon", d.get("rss", 0))) // 1048576
        out["cache"] = int(d.get("file", d.get("cache", 0))) // 1048576
        break
    return out
