"""Shared state of one Audiograft run (settings, database, clients) and small helpers used by every step."""
import copy
import json
import os
import re
import shutil
import statistics
import time
import traceback

import requests

from . import arr as arrmod, autoconf, downloads, media, mux, prefs, prowlarr as prowlarrmod, qbit as qbmod, releases, sync, titles
from .config import map_path

GB = 1024 ** 3


class UpToDate(Exception):
    """Name-level check: nothing better is available online (no download was needed)."""


class Cancelled(BaseException):
    """You pressed "Cancel" on a file that was being worked on: raised inside the worker, passes through the normal
    error handling (that is why it is not an Exception) and is caught only where the work is wrapped (run_guarded)."""


class Skip(Exception):
    """Not an error: nothing to do / nothing suitable."""


class BoundedDict(dict):
    """A dict that forgets its oldest entries past `limit`: caches must never grow forever."""
    def __init__(self, limit):
        super().__init__()
        self.limit = limit

    def __setitem__(self, k, v):
        super().__setitem__(k, v)
        while len(self) > self.limit:
            del self[next(iter(self))]


class Ctx:
    """Everything a step of the pipeline needs: settings, database, clients, caches. One instance for the whole program."""
    def __init__(self, settings, db):
        self.settings, self.db = settings, db
        self.progress_hook = None
        self._profiles = {}
        self._parsed = BoundedDict(20000)      # release name -> how Radarr/Sonarr read it (was unbounded: memory leak)
        self.rel_cache = BoundedDict(6)    # item key -> indexer results, so a name check and the detailed check search only once
        self.season_cache = BoundedDict(8)      # (series, season) -> (time, results of ONE search for the whole season)
        self.season_locks = {}
        self.backups = {}      # item key -> backup file made by the last replacement
        self.preflight = {"state": "pending", "checks": []}      # start-up checks (see preflight.py)
        self.stages = {}       # item key -> list of steps shown on the card (name, state, detail, start, end, pct)
        self.scan_info = {}    # what the last/current scan is doing (shown on the Library page)
        self.dlplan = {}       # item key -> the downloads this file needs ("version 2 of 3", progress): see process.dl_overview
        self.cancelled = set()            # files you asked to cancel: the work stops at its next step
        self.restart = set()              # ... and those to start again from zero afterwards
        self.story = BoundedDict(400)     # item key -> what the search is trying, step by step (shown on the file): see tell()
        self.worker = None                # set by the web server: used to queue the "start again from zero"
        self.resume = None     # what the last start-up carried on with (shown on the Library page): see Worker._resume

    def cfg(self):
        """Current settings (a fresh copy of the dict)."""
        return self.settings.get()

    def arr(self, kind):
        """A Radarr or Sonarr client built from the settings."""
        c = self.cfg()[kind]
        return arrmod.Arr(kind, c["url"], c["api_key"])

    def prowlarr(self):
        """A Prowlarr client built from the settings."""
        c = self.cfg()["prowlarr"]
        return prowlarrmod.Prowlarr(c["url"], c["api_key"])

    def parse(self, app, title):
        """How Radarr/Sonarr read a release name (cached): score, formats, languages, what it matches."""
        k = (app, title)
        if k not in self._parsed:
            try:
                self._parsed[k] = self.arr(app).parse(title)
            except arrmod.ArrError:
                self._parsed[k] = None
        return self._parsed[k]

    def qbit(self):
        """A qBittorrent client built from the settings."""
        c = self.cfg()["qbittorrent"]
        return qbmod.QBit(c["url"], c["username"], c["password"])

    def profile_summary(self, app, pid):
        """Quality-profile summary from Radarr/Sonarr, cached for 10 minutes."""
        hit = self._profiles.get((app, pid))
        if hit and time.time() - hit[0] < 600:
            return hit[1]
        summ = self.arr(app).profile_summary(pid)
        self._profiles[(app, pid)] = (time.time(), summ)
        return summ

    def log(self, key, msg, level="info"):
        """Log a message for an item (key=None for general messages)."""
        self.db.log(key, level, msg)

    def stage(self, key, sid, name=None, state="run", detail="", pct=None):
        """Show a step of the work on the item's card: state run | done | fail | skip. Timers are kept per step."""
        lst = self.stages.setdefault(key, [])
        st = next((x for x in lst if x["id"] == sid), None)
        if st is None:
            st = {"id": sid, "name": name or sid, "state": "run", "detail": "", "start": time.time(), "end": None, "pct": None}
            lst.append(st)
        if name:
            st["name"] = name
        st["state"], st["detail"] = state, detail or st["detail"]
        try:
            self.db.update_item(key, step=f"{st['name']}: {st['detail']}" if st["detail"] else st["name"],
                                progress=st["pct"] if st["pct"] is not None else 0)
        except Exception:  # noqa: BLE001
            pass
        if pct is not None:
            st["pct"] = pct
        if state != "run" and not st["end"]:
            st["end"] = time.time()

    def tell(self, key, kind, *args):
        """Add one line to the story shown on the file ("trying version 2", "did not work, next one"...). Kept short."""
        lst = self.story.setdefault(key, [])
        lst.append({"k": kind, "a": [a if isinstance(a, (int, float)) else str(a)[:140] for a in args], "t": round(time.time())})
        del lst[:-40]

    def step(self, key, step, pct=0):
        """Tell the web page what this item is doing now, and how far along (0-100). Also where a "Cancel" takes effect."""
        if key in self.cancelled:
            raise Cancelled()
        self.db.update_item(key, step=step, progress=pct)


def local_path(cfg, p, kind="arr"):
    """Translate a Radarr/Sonarr path into the path Audiograft sees (folder translation setting)."""
    return map_path(p, cfg["path_maps"].get(kind, []))


def effective_prefs(ctx, item):
    """Your menu, adjusted for THIS movie/series: its own Radarr/Sonarr quality profile decides the allowed
    resolutions and (when you left the bitrate window at 0 = automatic) the size limit."""
    P = copy.deepcopy(ctx.cfg()["preferences"])
    if not P.get("follow_arr_profile", True) or not item.get("profile_id"):
        return P
    try:
        s = ctx.profile_summary(item["app"], item["profile_id"])
    except Exception:  # noqa: BLE001
        return P
    V = P["video"]
    if s["resolutions"] and not V.get("resolution_order"):       # your own list always wins
        V["resolution_order"] = s["resolutions"]
    if not V.get("max_mbps") and s["max_kbps"]:                  # 0 = automatic: use the profile's limit
        V["max_kbps"] = s["max_kbps"]
    if not V.get("min_mbps") and s["min_kbps"]:
        V["min_kbps"] = s["min_kbps"]
    return P


# ================================================================== scan


def cleanup(ctx, handles):
    """Remove downloads from the clients (and their files). Failures are logged and retried by the janitor."""
    downloads.delete(ctx.cfg(), handles, "files of this item no longer needed")
