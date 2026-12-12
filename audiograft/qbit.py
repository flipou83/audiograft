"""Minimal qBittorrent Web API client (torrents only for now)."""
import time

import requests

VIDEO_EXT = (".mkv", ".mp4", ".m4v", ".m2ts", ".ts")


class QbitError(Exception):
    pass


def _wait(find, timeout, every=2):
    end = time.time() + timeout
    while time.time() < end:
        got = find()
        if got:
            return got
        time.sleep(every)
    return None


class QBit:
    def __init__(self, url, user="", password=""):
        url = (url or "").strip()
        if url and "://" not in url:
            url = "http://" + url                       # "192.168.1.5:8080" is accepted too
        for tail in ("/api/v2", "/api", "/index.html"):
            if url.rstrip("/").endswith(tail):
                url = url.rstrip("/")[: -len(tail)]
        self.base, self.user, self.pw = url.rstrip("/"), (user or "").strip(), password or ""
        self.s = requests.Session()
        self.logged = False

    def _login(self):
        last = None
        for hdrs in ({"Referer": self.base + "/", "Origin": self.base}, {}):      # then once without the CSRF headers
            try:
                r = self.s.post(f"{self.base}/api/v2/auth/login", data={"username": self.user, "password": self.pw},
                                headers=hdrs, timeout=30)
            except requests.RequestException as e:
                raise QbitError(f"qBittorrent not reachable at {self.base}: {e}") from e
            body = (r.text or "").strip()
            if body == "Ok.":
                self.logged = True
                return
            last = r
            if r.ok:                                    # 2xx without "Ok." (e.g. HTTP 204): judge by what comes next
                try:
                    v = self.s.get(f"{self.base}/api/v2/app/version", timeout=15)
                except requests.RequestException:
                    v = None
                if v is not None and v.status_code == 200 and v.text.strip():
                    self.logged = True
                    return
            if "banned" in body.lower() or body == "Fails.":
                break
        r, body = last, (last.text or "").strip()
        if "banned" in body.lower():
            raise QbitError("qBittorrent has BANNED Audiograft's address after too many failed logins "
                            "(restart qBittorrent to lift the ban, or wait about an hour, then test again)")
        if body == "Fails.":
            raise QbitError(f"qBittorrent refused the user name or password (user '{self.user}', password of {len(self.pw)} characters): "
                            "retype them; the address itself is correct since qBittorrent answered")
        if r.status_code in (401, 403):
            raise QbitError(f"qBittorrent answered HTTP {r.status_code} at {self.base}: in qBittorrent, Options > Web UI, untick "
                            "'Enable Cross-Site Request Forgery (CSRF) protection' and 'Enable Host header validation', "
                            "or tick 'Bypass authentication for clients in whitelisted IP subnets' and add Audiograft's address")
        if r.status_code == 404:
            raise QbitError(f"qBittorrent answered HTTP 404 at {self.base}: check the address (http://IP:port) and that the Web UI is on")
        raise QbitError(f"qBittorrent login refused (HTTP {r.status_code}: {body[:80] or 'empty answer'}) at {self.base}")

    def _call(self, method, path, retry=True, **kw):
        if not self.logged and (self.user or self.pw):
            self._login()
        try:
            r = self.s.request(method, f"{self.base}/api/v2/{path}", timeout=60, **kw)
        except requests.RequestException as e:
            raise QbitError(f"qBittorrent: {e}") from e
        if r.status_code == 403 and retry:
            self.logged = False
            return self._call(method, path, retry=False, **kw)
        if r.status_code in (401, 403) and not (self.user or self.pw):
            raise QbitError("qBittorrent asks for a login but no user name / password is filled in: fill both in "
                            "(or enable 'Bypass authentication for clients in whitelisted IP subnets' in qBittorrent)")
        if r.status_code >= 400:
            raise QbitError(f"qBittorrent {path}: HTTP {r.status_code}")
        return r

    def version(self):
        return self._call("GET", "app/version").text

    def add(self, url, category, tag, save_path=""):
        data = {"urls": url, "category": category, "tags": tag, "firstLastPiecePrio": "true", "sequentialDownload": "true"}
        if save_path:
            data.update({"savepath": save_path, "autoTMM": "false"})
        r = self._call("POST", "torrents/add", data=data)
        if "Fails" in r.text:
            raise QbitError("qBittorrent refused the torrent")

    def info(self, tag):
        return self._call("GET", "torrents/info", params={"tag": tag}).json()

    def wait_hash(self, tag, timeout=120):
        end = time.time() + timeout
        while time.time() < end:
            t = self.info(tag)
            if t:
                return t[0]["hash"]
            time.sleep(2)
        raise QbitError("torrent did not appear in qBittorrent")

    def find_by_name(self, same, since, timeout=120):
        """The torrent Prowlarr just sent (we cannot tag it): newest first, added after `since`, name matches."""
        def look():
            for t in self._call("GET", "torrents/info", params={"sort": "added_on", "reverse": "true", "limit": 40}).json():
                if t.get("added_on", 0) >= since - 15 and same(t.get("name")):
                    return t["hash"]
        h = _wait(look, timeout)
        if not h:
            raise QbitError("the torrent sent by Prowlarr did not show up in qBittorrent (is it the same qBittorrent?)")
        return h

    def files(self, h):
        return self._call("GET", "torrents/files", params={"hash": h}).json()

    def wait_files(self, h, timeout=180):
        end = time.time() + timeout
        while time.time() < end:
            f = self.files(h)
            if f:
                return f
            time.sleep(3)
        raise QbitError("could not get the file list (no peers / metadata?)")

    def only_file(self, h, files, keep_idx):
        others = "|".join(str(f["index"]) for f in files if f["index"] != keep_idx)
        if others:
            self._call("POST", "torrents/filePrio", data={"hash": h, "id": others, "priority": 0})
        self._call("POST", "torrents/filePrio", data={"hash": h, "id": str(keep_idx), "priority": 7})

    def one(self, h):
        r = self._call("GET", "torrents/info", params={"hashes": h}).json()
        return r[0] if r else None

    def delete(self, h, files=True):
        self._call("POST", "torrents/delete", data={"hashes": h, "deleteFiles": "true" if files else "false"})

    def pause(self, h):
        for ep in ("torrents/pause", "torrents/stop"):
            try:
                self._call("POST", ep, data={"hashes": h})
                return
            except QbitError:
                continue
