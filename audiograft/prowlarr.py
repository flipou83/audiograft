"""Prowlarr API (v1). Prowlarr already knows your indexers AND your download clients, and it keeps Radarr and
Sonarr results apart, so Audiograft can search through it and let it hand the download to your clients."""
import re
import time

import requests

from . import inflight, net


class ProwlarrError(Exception):
    """Prowlarr could not be reached or answered with an error."""
    pass


MOVIE_CATS, TV_CATS = 2000, 5000


class Prowlarr:
    """Client for Prowlarr: search all indexers, list indexers and download clients, grab a release."""
    def __init__(self, url, api_key, timeout=60):
        self.base, self.key, self.timeout = (url or "").rstrip("/"), api_key, timeout

    def _req(self, method, path, timeout=None, **kw):
        """One API call with the API key (tracked for the 'waiting' panel)."""
        try:
            with inflight.track("Prowlarr", f"{method} {path}"):
                r = net.session(self.base).request(method, f"{self.base}/api/v1/{path}", headers={"X-Api-Key": self.key},
                                                    timeout=(net.CONNECT_TIMEOUT, timeout or self.timeout), **kw)
            r.raise_for_status()
            return r.json() if r.content else None
        except (requests.RequestException, ValueError) as e:
            raise ProwlarrError(f"Prowlarr: {e}") from e

    def status(self):
        """Application name and version (connection test)."""
        s = self._req("GET", "system/status")
        return f"{s.get('appName', 'Prowlarr')} {s.get('version', '')}"

    def search(self, query, tv=False, limit=200):
        """All indexers at once. Result keys: guid, title, size, protocol, seeders, indexerId, indexer,
        downloadUrl, magnetUrl, publishDate."""
        params = {"query": query, "type": "search", "indexerIds": -1, "categories": [TV_CATS if tv else MOVIE_CATS],
                  "limit": limit}
        return self._req("GET", "search", params=params, timeout=100) or []

    def indexers(self):
        """Enabled indexers: [{'id', 'name'}]"""
        return [{"id": i["id"], "name": i.get("name", str(i["id"]))} for i in (self._req("GET", "indexer") or []) if i.get("enable", True)]

    def search_one(self, indexer_id, query, tv=False, limit=200, timeout=40):
        """Search one indexer (so one slow indexer never blocks the others)."""
        params = {"query": query, "type": "search", "indexerIds": indexer_id, "categories": [TV_CATS if tv else MOVIE_CATS],
                  "limit": limit}
        return self._req("GET", "search", params=params, timeout=timeout) or []

    def grab(self, rel):
        """Ask Prowlarr to send this release to ITS download client (the one you configured in Prowlarr)."""
        if rel.get("guid") is None or rel.get("indexerId") is None:
            raise ProwlarrError("release has no guid/indexerId")
        self._req("POST", "search", json={"guid": rel["guid"], "indexerId": rel["indexerId"]}, timeout=120)

    def download_clients(self):
        """-> [{name, kind: qbittorrent|sabnzbd|other, host, port, ssl, base, category, username, password, api_key}]
        Secrets may come back masked: they are returned as '' in that case."""
        out = []
        for c in self._req("GET", "downloadclient") or []:
            f = {x.get("name"): x.get("value") for x in c.get("fields", [])}
            impl = (c.get("implementation") or "").lower()
            kind = "qbittorrent" if "qbit" in impl else "sabnzbd" if "sab" in impl else "other"

            def clean(v):
                """A client field as text, ignoring Prowlarr's hidden-value placeholder."""
                return "" if v in (None, "********") else str(v)
            cat = f.get("category") or f.get("movieCategory") or f.get("tvCategory") or ""
            out.append({"name": c.get("name"), "kind": kind, "enabled": c.get("enable", True),
                        "host": f.get("host") or "", "port": f.get("port"), "ssl": bool(f.get("useSsl")),
                        "base": f.get("urlBase") or "", "category": cat, "username": clean(f.get("username")),
                        "password": clean(f.get("password")), "api_key": clean(f.get("apiKey"))})
        return out


def client_url(c):
    """Address of a download client as Prowlarr stores it (host, port, base path)."""
    base = ("/" + c["base"].strip("/")) if c.get("base") else ""
    port = f":{c['port']}" if c.get("port") else ""
    return f"{'https' if c.get('ssl') else 'http'}://{c['host']}{port}{base}"


def norm(s):
    """A name reduced to lowercase letters and digits, to compare release names."""
    return re.sub(r"[^a-z0-9]+", " ", (s or "").lower()).strip()


def same_name(a, b):
    """Is a download client's item name the release title we asked Prowlarr for?"""
    import difflib
    x, y = norm(a), norm(b)
    return bool(x and y) and (x == y or difflib.SequenceMatcher(None, x, y).ratio() >= 0.93)


def wait_for(find, timeout, every=2):
    """Call find() until it returns something or the time is up."""
    end = time.time() + timeout
    while time.time() < end:
        got = find()
        if got:
            return got
        time.sleep(every)
    return None
