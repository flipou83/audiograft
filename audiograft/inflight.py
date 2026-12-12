"""Which HTTP calls are waiting right now (service, address, seconds). Shown on the Library page so a stuck call is visible."""
import threading
import time
from contextlib import contextmanager

_lock = threading.Lock()
_calls = {}
_n = 0


@contextmanager
def track(service, what):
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
