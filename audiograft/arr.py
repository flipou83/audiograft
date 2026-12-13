"""Radarr / Sonarr API. Radarr/Sonarr already know your quality profile and the indexers (via Prowlarr), so we
simply ask them for the list of releases and re-use their scoring."""
import requests

from . import inflight, langs, net


class ArrError(Exception):
    """Radarr or Sonarr could not be reached or answered with an error."""
    pass


class Arr:
    """Client for Radarr/Sonarr (API v3): list files, read scores, search releases, rescan, protect an item."""
    def __init__(self, kind, url, api_key, timeout=60):
        self.kind, self.base, self.key, self.timeout = kind, (url or "").rstrip("/"), api_key, timeout

    def _req(self, method, path, timeout=None, **kw):
        """One API call with the API key; errors become ArrError. Tracked so a stuck call is visible in the page."""
        try:
            with inflight.track(self.kind.capitalize(), f"{method} {path}"):
                r = net.session(self.base).request(method, f"{self.base}/api/v3/{path}", headers={"X-Api-Key": self.key},
                                                    timeout=(net.CONNECT_TIMEOUT, timeout or self.timeout), **kw)
            r.raise_for_status()
            return r.json() if r.content else None
        except requests.RequestException as e:
            raise ArrError(f"{self.kind}: {e}") from e

    def status(self):
        """Application name and version (connection test)."""
        s = self._req("GET", "system/status")
        return f"{s.get('appName', self.kind)} {s.get('version', '')}"

    # ----------------------------------------------------------- items
    def items(self, meta=None):
        """Yield one dict per media file: key, title, path, ids, original language, quality profile.
        `meta` (a dict) receives {"total": N} when the number is known up front."""
        meta = meta if meta is not None else {}
        if self.kind == "radarr":
            movies = self._req("GET", "movie", timeout=180)
            meta["total"] = sum(1 for m in movies if m.get("hasFile") and m.get("movieFile"))
            scores = {}                     # movieFile id -> score, asked in batches when the list does not carry it
            need = [m["movieFile"]["id"] for m in movies if m.get("hasFile") and m.get("movieFile")
                    and m["movieFile"].get("customFormatScore") is None and m["movieFile"].get("id")]
            for i in range(0, len(need), 100):
                meta["note"] = f"Radarr: reading scores ({min(i + 100, len(need))}/{len(need)})"
                chunk = need[i:i + 100]
                try:
                    for x in self._req("GET", "moviefile", params={"movieFileIds": chunk}, timeout=120) or []:
                        scores[x["id"]] = x.get("customFormatScore")
                except ArrError:
                    pass
            for m in movies:
                f = m.get("movieFile")
                if not m.get("hasFile") or not f:
                    continue
                if f.get("customFormatScore") is None:
                    if scores.get(f.get("id")) is not None:
                        f = {**f, "customFormatScore": scores[f["id"]]}
                    elif f.get("id") not in scores:          # the batch did not answer: ask for this one movie
                        try:
                            one = self._req("GET", "moviefile", params={"movieId": m["id"]}) or []
                            f = {**f, **(one[0] if one else {})}
                        except ArrError:
                            pass
                yield {"key": f"radarr-{m['id']}", "app": "radarr", "arr_id": m["id"], "search_id": m["id"],
                       "title": f"{m['title']} ({m.get('year', '')})", "path": f["path"], "size": f.get("size"),
                       "orig_lang": langs.norm((m.get("originalLanguage") or {}).get("name")),
                       "profile_id": m.get("qualityProfileId"), "arr_score": f.get("customFormatScore")}
        else:
            all_series = self._req("GET", "series", timeout=180)
            meta["total"] = sum((x.get("statistics") or {}).get("episodeFileCount") or 0 for x in all_series)
            todo = [s for s in all_series if (s.get("statistics") or {}).get("episodeFileCount")]

            def load(s):                                   # 2 calls per series: done 4 series at a time, results kept in order
                """Read the files and episodes of one series."""
                files = {f["id"]: f for f in self._req("GET", "episodefile", params={"seriesId": s["id"]})}
                return s, files, self._req("GET", "episode", params={"seriesId": s["id"]})
            from concurrent.futures import ThreadPoolExecutor
            pool = ThreadPoolExecutor(4)
            try:
                from collections import deque
                window, nxt = deque(), 0
                while nxt < len(todo) or window:
                    while nxt < len(todo) and len(window) < 8:       # never more than 8 series read ahead (memory)
                        window.append(pool.submit(load, todo[nxt]))
                        nxt += 1
                    s, files, eps = window.popleft().result()
                    yield from self._series_items(s, files, eps)
            finally:
                pool.shutdown(wait=False, cancel_futures=True)

    def _series_items(self, s, files, eps):
        """Turn a series' episode files into inventory items (one per episode file)."""
        first = {}
        for e in eps:
            if e.get("episodeFileId") and e["episodeFileId"] not in first:
                first[e["episodeFileId"]] = e
        for fid, f in files.items():
            e = first.get(fid)
            if not e:
                continue
            yield {"key": f"sonarr-{fid}", "app": "sonarr", "arr_id": fid, "search_id": e["id"],
                   "title": f"{s['title']} S{e['seasonNumber']:02d}E{e['episodeNumber']:02d}",
                   "path": f["path"], "size": f.get("size"), "season": e["seasonNumber"],
                   "episode": e["episodeNumber"], "series_id": s["id"],
                   "orig_lang": langs.norm((s.get("originalLanguage") or {}).get("name")),
                   "profile_id": s.get("qualityProfileId"), "arr_score": f.get("customFormatScore")}

    def parse(self, title):
        """Ask Radarr/Sonarr how they read a release name. -> {'score', 'formats', 'languages', 'match'}
        'match' = ids of what it was matched to (movie id, or series id + episode ids). None if it is unknown."""
        j = self._req("GET", "parse", params={"title": title}) or {}
        if self.kind == "radarr":
            m = j.get("movie") or {}
            match = {"movie": m.get("id")} if m.get("id") else None
        else:
            s = j.get("series") or {}
            match = {"series": s.get("id"), "episodes": [e["id"] for e in j.get("episodes") or []]} if s.get("id") else None
        return {"score": j.get("customFormatScore"), "formats": [c.get("name") for c in j.get("customFormats") or []],
                "languages": j.get("languages") or [], "match": match}

    def is_same_item(self, info, item):
        """True when Radarr/Sonarr's reading of a release name matches this movie/episode."""
        m = (info or {}).get("match")
        if not m:
            return False
        if self.kind == "radarr":
            return m.get("movie") == item["arr_id"]
        return item["search_id"] in (m.get("episodes") or [])

    def releases(self, item):
        """Releases Radarr/Sonarr themselves found for an item (interactive search)."""
        pid = "movieId" if self.kind == "radarr" else "episodeId"
        return self._req("GET", "release", params={pid: item["search_id"]}, timeout=240) or []

    def protocol_policy(self, item):
        """Which protocol does Radarr/Sonarr prefer for this item? Reads its Delay Profile (the one that
        matches the item's tags, else the default). -> (preferred, allowed set)"""
        try:
            profiles = sorted(self._req("GET", "delayprofile"), key=lambda p: p.get("order", 0))
            obj = self._req("GET", f"movie/{item['arr_id']}" if self.kind == "radarr" else f"series/{item['series_id']}")
            tags = set(obj.get("tags") or [])
        except (ArrError, KeyError, TypeError):
            return "usenet", {"usenet", "torrent"}
        chosen = next((p for p in profiles if p.get("tags") and tags & set(p["tags"])), None) \
            or next((p for p in profiles if not p.get("tags")), profiles[0] if profiles else {})
        pref = chosen.get("preferredProtocol", "usenet")
        pref = {1: "usenet", 2: "torrent"}.get(pref, str(pref).lower())
        allowed = {n for n, k in (("usenet", "enableUsenet"), ("torrent", "enableTorrent")) if chosen.get(k, True)}
        return pref, allowed or {"usenet", "torrent"}

    def preferred_protocols(self):
        """Read the default Delay Profile (Settings > Profiles > Delay Profiles): which protocol you prefer."""
        out = {"preferred": "usenet", "usenet": True, "torrent": True}
        try:
            profs = self._req("GET", "delayprofile") or []
        except ArrError:
            return out
        untagged = [p for p in profs if not p.get("tags")] or profs
        if not untagged:
            return out
        p = max(untagged, key=lambda x: x.get("order", 0))
        pref = p.get("preferredProtocol", "usenet")
        pref = {1: "usenet", 2: "torrent"}.get(pref, str(pref).lower())
        out.update(preferred=pref if pref in ("usenet", "torrent") else "usenet",
                   usenet=bool(p.get("enableUsenet", True)), torrent=bool(p.get("enableTorrent", True)))
        return out

    def min_format_score(self, profile_id):
        """Minimum custom-format score of a quality profile (0 if unreadable)."""
        try:
            return int(self._req("GET", f"qualityprofile/{profile_id}").get("minFormatScore") or 0)
        except (ArrError, TypeError, ValueError):
            return 0

    def rescan(self, item):
        """Ask Radarr/Sonarr to rescan the item's folder (after a replacement). Returns the command id."""
        if self.kind == "radarr":
            body = {"name": "RescanMovie", "movieId": item["arr_id"]}
        else:
            body = {"name": "RescanSeries", "seriesId": item.get("series_id") or 0}
        r = self._req("POST", "command", json=body) or {}
        return r.get("id")

    def has_file(self, item):
        """Does Radarr/Sonarr still have a file recorded for this item? (False once a rescan found it gone.)"""
        if self.kind == "radarr":
            return bool(self._req("GET", "moviefile", params={"movieId": item["arr_id"]}))
        try:
            return bool(self._req("GET", f"episodefile/{item['arr_id']}"))
        except ArrError as e:
            if "404" in str(e):
                return False
            raise

    def wait_command(self, cmd_id, timeout=180):
        """Wait (up to 3 minutes) for a Radarr/Sonarr command to finish."""
        import time
        end = time.time() + timeout
        while cmd_id and time.time() < end:
            st = (self._req("GET", f"command/{cmd_id}") or {}).get("status")
            if st in ("completed", "failed", "aborted", "cancelled"):
                return st
            time.sleep(2)
        return None

    # ----------------------------------------------------------- what Radarr/Sonarr think of the file
    def file_score(self, item, path=None):
        """-> {'score': int|None, 'cutoff_not_met': bool|None, 'quality': str|None} for the item's current file.
        After a rename the file has a new id (Sonarr), so it can be looked up by its path."""
        try:
            if self.kind == "radarr":
                files = self._req("GET", "moviefile", params={"movieId": item["arr_id"]}) or []
                f = files[0] if files else {}
            elif path:
                files = self._req("GET", "episodefile", params={"seriesId": item["series_id"]}) or []
                f = next((x for x in files if x.get("path") == path), {})
            else:
                f = self._req("GET", f"episodefile/{item['arr_id']}") or {}
        except ArrError:
            return {"score": None, "cutoff_not_met": None, "quality": None}
        return {"score": f.get("customFormatScore"), "cutoff_not_met": f.get("qualityCutoffNotMet"),
                "quality": ((f.get("quality") or {}).get("quality") or {}).get("name")}

    def protect(self, item, tag="audiograft"):
        """Stop Radarr/Sonarr from searching/upgrading (and so replacing) this file, and tag it for easy filtering."""
        if self.kind == "radarr":
            m = self._req("GET", f"movie/{item['arr_id']}")
            m["monitored"] = False
            m["tags"] = sorted(set(m.get("tags") or []) | {self._tag_id(tag)})
            self._req("PUT", f"movie/{item['arr_id']}", json=m)
        else:
            eps = [e for e in self._req("GET", "episode", params={"seriesId": item["series_id"]})
                   if e.get("episodeFileId") == item["arr_id"]]
            for e in eps:
                e["monitored"] = False
                self._req("PUT", f"episode/{e['id']}", json=e)

    def _tag_id(self, label):
        """Id of a tag, or None."""
        for t in self._req("GET", "tag") or []:
            if t.get("label") == label:
                return t["id"]
        return self._req("POST", "tag", json={"label": label})["id"]

    # ----------------------------------------------------------- quality settings (for auto-filling the menu)
    def profile_summary(self, pid):
        """A quality profile in simple terms: allowed resolutions, size limits (kb/s), cutoff, minimum score."""
        prof = self._req("GET", f"qualityprofile/{pid}")
        defs = {d["quality"]["id"]: d for d in self._req("GET", "qualitydefinition") or []}
        allowed = []

        def walk(items, inherited=False):
            """Collect the allowed qualities of a profile (groups included)."""
            for it in items:
                ok = inherited or bool(it.get("allowed"))
                if it.get("items"):
                    walk(it["items"], ok)
                elif ok and it.get("quality"):
                    allowed.append(it["quality"])
        walk(prof.get("items", []))
        res = sorted({q.get("resolution") or 0 for q in allowed if q.get("resolution")}, reverse=True)
        names = [("2160p" if r >= 1900 else "1080p" if r >= 1000 else "720p" if r >= 700 else "sd") for r in res]
        resolutions = list(dict.fromkeys(names))
        mins = [defs[q["id"]].get("minSize") or 0 for q in allowed if q["id"] in defs]
        maxs = [defs[q["id"]].get("maxSize") or 0 for q in allowed if q["id"] in defs]

        def kbps(mb_per_min):                       # size limits in Radarr/Sonarr are MB per minute (video + audio)
            """Convert Radarr/Sonarr's MB-per-minute limit into kb/s."""
            return int(mb_per_min * 8 * 1048576 / 60 / 1000)
        unlimited = any(m == 0 for m in maxs) or not maxs
        return {"name": prof.get("name"), "resolutions": resolutions,
                "min_kbps": kbps(min(mins)) if mins and min(mins) else 0,
                "max_kbps": 0 if unlimited else kbps(max(maxs)),
                "min_score": int(prof.get("minFormatScore") or 0),
                "cutoff_score": int(prof.get("cutoffFormatScore") or 0),
                "upgrade_allowed": bool(prof.get("upgradeAllowed", True)),
                "formats": [(f.get("name", ""), int(f.get("score") or 0)) for f in prof.get("formatItems") or []]}
