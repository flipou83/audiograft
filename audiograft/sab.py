"""Minimal SABnzbd API client (Usenet)."""
import requests


class SabError(Exception):
    """Anything that went wrong talking to SABnzbd."""
    pass


class SAB:
    """Minimal SABnzbd API client (Usenet): add an NZB, read its state, delete it, list jobs."""
    def __init__(self, url, api_key):
        self.base, self.key = (url or "").rstrip("/"), api_key

    def _get(self, **params):
        """One API call; converts network and SABnzbd errors into SabError."""
        try:
            r = requests.get(f"{self.base}/api", params={**params, "apikey": self.key, "output": "json"}, timeout=60)
            r.raise_for_status()
            j = r.json()
        except (requests.RequestException, ValueError) as e:
            raise SabError(f"SABnzbd: {e}") from e
        if isinstance(j, dict) and j.get("error"):
            raise SabError(f"SABnzbd: {j['error']}")
        return j

    def version(self):
        """SABnzbd's version string (connection test)."""
        return self._get(mode="version").get("version", "?")

    def add_url(self, url, category, name):
        """Give SABnzbd an NZB link, in Audiograft's own category. Returns the job id (nzo_id)."""
        j = self._get(mode="addurl", name=url, cat=category, nzbname=name[:120])
        ids = j.get("nzo_ids") or []
        if not j.get("status") or not ids:
            raise SabError("SABnzbd refused the NZB")
        return ids[0]

    def find_by_name(self, same, since, timeout=120):
        """The NZB Prowlarr just sent: look in the queue, then in the history, for a matching name."""
        import time
        end = time.time() + timeout
        while time.time() < end:
            for s in self._get(mode="queue").get("queue", {}).get("slots", []):
                if same(s.get("filename")):
                    return s.get("nzo_id")
            for s in self._get(mode="history", limit=20).get("history", {}).get("slots", []):
                if same(s.get("name")) and (s.get("completed") or 0) >= since - 15:
                    return s.get("nzo_id")
            time.sleep(2)
        raise SabError("the NZB sent by Prowlarr did not show up in SABnzbd (is it the same SABnzbd?)")

    def status(self, nzo_id):
        """-> {'state': queued|downloading|post|completed|failed|gone, 'progress': 0..1, 'path': str|None, 'msg': str}"""
        q = self._get(mode="queue").get("queue", {})
        for s in q.get("slots", []):
            if s.get("nzo_id") == nzo_id:
                st = (s.get("status") or "").lower()
                pct = float(s.get("percentage") or 0) / 100
                return {"state": "downloading" if st in ("downloading", "fetching") else "queued",
                        "progress": pct, "path": None, "msg": st}
        h = self._get(mode="history", nzo_ids=nzo_id).get("history", {})
        for s in h.get("slots", []):
            if s.get("nzo_id") == nzo_id:
                st = (s.get("status") or "").lower()
                if st == "completed":
                    return {"state": "completed", "progress": 1.0, "path": s.get("storage"), "msg": ""}
                if st == "failed":
                    return {"state": "failed", "progress": 1.0, "path": None, "msg": s.get("fail_message") or "failed"}
                return {"state": "post", "progress": 1.0, "path": None, "msg": st}
        return {"state": "gone", "progress": 0.0, "path": None, "msg": "not found in SABnzbd"}

    def delete(self, nzo_id):
        """Remove a job and its files, whether it is still queued or already finished. SABnzbd answers "ok" for an id it
        does not know, so one of the two calls always 'works'; an error is raised only if SABnzbd could not be reached
        at all (the caller then keeps the job written down and tries again later)."""
        errors = []
        for mode_args in ({"mode": "queue", "name": "delete", "value": nzo_id, "del_files": 1},
                          {"mode": "history", "name": "delete", "value": nzo_id, "del_files": 1}):
            try:
                self._get(**mode_args)
            except SabError as e:
                errors.append(e)
        if len(errors) == 2:
            raise errors[0]

    def jobs(self, category):
        """Every job of Audiograft's own category: still in the queue, or finished (in the history)."""
        out = []
        for sl in self._get(mode="queue").get("queue", {}).get("slots", []):
            if (sl.get("cat") or "") == category:
                out.append({"id": sl.get("nzo_id"), "name": sl.get("filename"), "where": "queue", "done": None, "path": None})
        for sl in self._get(mode="history", limit=1000, category=category).get("history", {}).get("slots", []):
            if (sl.get("category") or "") == category:
                out.append({"id": sl.get("nzo_id"), "name": sl.get("name"), "where": "history",
                            "done": float(sl.get("completed") or 0) or None, "path": sl.get("storage")})
        return out

    def folders(self):
        """SABnzbd's own download and finished folders as it sees them: (incomplete, complete)."""
        m = self._get(mode="get_config", section="misc").get("config", {}).get("misc", {})
        return m.get("download_dir"), m.get("complete_dir")

    def free_gb(self):
        """Smallest free space (GB) of SABnzbd's temporary and final folders, or None."""
        q = self._get(mode="queue").get("queue", {})
        vals = []
        for k in ("diskspace1", "diskspace2"):
            try:
                vals.append(float(q.get(k)))
            except (TypeError, ValueError):
                pass
        return min(vals) if vals else None


Sab = SAB   # name used by the web page
