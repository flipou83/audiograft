"""One shared HTTP session per service (the connection is kept open and the address is looked up only once), IPv4 only.
Without this, every call re-resolved the address: a name that also resolves to an unreachable address (IPv6, a second
network card...) cost 8 seconds per attempt."""
import socket
import threading

import requests
import urllib3.util.connection as _conn

_conn.allowed_gai_family = lambda: socket.AF_INET        # no IPv6 attempts
_sessions = {}
_lock = threading.Lock()
CONNECT_TIMEOUT = 4


def session(base):
    """One shared HTTP session per service address (reuses connections)."""
    with _lock:
        s = _sessions.get(base)
        if s is None:
            s = requests.Session()
            ad = requests.adapters.HTTPAdapter(pool_connections=4, pool_maxsize=16)
            s.mount("http://", ad)
            s.mount("https://", ad)
            _sessions[base] = s
        return s
