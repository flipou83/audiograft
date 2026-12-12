"""The whole workflow for one movie / episode:
   scan -> look at the file -> ask Radarr/Sonarr for releases -> remember them in the release database ->
   plan the best combination -> download what is needed -> check cut + sound alignment -> (approval) ->
   assemble with mkvmerge -> verify nothing was lost -> replace the file -> tell Radarr/Sonarr."""
import copy
import json
import os
import statistics
import re
import shutil
import time
import traceback

import requests

from . import arr as arrmod, autoconf, downloads, media, mux, prefs, prowlarr as prowlarrmod, qbit as qbmod, releases, sync, titles
from .config import map_path

GB = 1024 ** 3


class UpToDate(Exception):
    """Name-level check: nothing better is available online (no download was needed)."""


class Skip(Exception):
    """Not an error: nothing to do / nothing suitable."""


class Ctx:
    def __init__(self, settings, db):
        self.settings, self.db = settings, db
        self.progress_hook = None
        self._profiles = {}
        self._parsed = {}
        self.rel_cache = {}    # item key -> indexer results, so a name check and the detailed check search only once
        self.backups = {}      # item key -> backup file made by the last replacement
        self.preflight = {"state": "pending", "checks": []}      # start-up checks (see preflight.py)
        self.stages = {}       # item key -> list of steps shown on the card (name, state, detail, start, end, pct)
        self.scan_info = {}    # what the last/current scan is doing (shown on the Library page)

    def cfg(self):
        return self.settings.get()

    def arr(self, kind):
        c = self.cfg()[kind]
        return arrmod.Arr(kind, c["url"], c["api_key"])

    def prowlarr(self):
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
        c = self.cfg()["qbittorrent"]
        return qbmod.QBit(c["url"], c["username"], c["password"])

    def profile_summary(self, app, pid):
        hit = self._profiles.get((app, pid))
        if hit and time.time() - hit[0] < 600:
            return hit[1]
        summ = self.arr(app).profile_summary(pid)
        self._profiles[(app, pid)] = (time.time(), summ)
        return summ

    def log(self, key, msg, level="info"):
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

    def step(self, key, step, pct=0):
        self.db.update_item(key, step=step, progress=pct)


def local_path(cfg, p, kind="arr"):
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
def scan(ctx):
    try:
        _scan(ctx)
    finally:
        if ctx.scan_info.get("running"):
            ctx.scan_info.update(running=False, finished=time.time(), phase="done", title="")


def _scan(ctx):
    cfg = ctx.cfg()
    n = 0
    info = ctx.scan_info = {"running": True, "started": time.time(), "finished": None, "app": "", "phase": "",
                            "done": 0, "total": None, "title": "", "errors": [], "counts": {}}
    enabled = [k for k in ("radarr", "sonarr") if cfg[k]["enabled"]]
    if not enabled:
        info["errors"].append("Neither Radarr nor Sonarr is enabled: turn one on in Settings")
    for kind in enabled:
        ctx.log(None, f"Scanning {kind}...")
        info.update(app=kind, phase="asking", done=0, total=None, title="")
        meta, seen = {}, set()
        try:
            for it in ctx.arr(kind).items(meta):
                info["phase"], info["total"], info["title"] = "analysing", meta.get("total"), it["title"]
                seen.add(it["key"])
                try:
                    n += _register(ctx, cfg, it)
                except Exception as e:  # noqa: BLE001
                    ctx.log(it["key"], f"analysis failed: {e}", "error")
                info["done"] += 1
        except Exception as e:  # noqa: BLE001
            ctx.log(None, str(e), "error")
            info["errors"].append(str(e))
            continue
        info["counts"][kind] = len(seen)
        if seen:
            for old in ctx.db.list_items():
                if old["app"] == kind and old["key"] not in seen and old["status"] not in ("queued", "running", "awaiting_approval"):
                    ctx.db.delete_item(old["key"])
        elif not info["errors"]:
            info["errors"].append(f"{kind.capitalize()} answered but has no files on disk")
    info.update(running=False, finished=time.time(), phase="done", title="")
    ctx.log(None, f"Scan finished ({n} files analysed)")


def _register(ctx, cfg, it):
    key = it["key"]
    lp = local_path(cfg, it["path"])
    old = ctx.db.get_item(key)
    fields = {k: v for k, v in it.items() if k != "key"}
    fields["path"] = it["path"]
    try:
        st = os.stat(lp)
    except OSError:
        ctx.db.upsert_item(key, **fields, status="failed", note="file not found - check path mapping")
        return 0
    ext = os.path.splitext(lp)[1].lower()
    if ext not in MUX_EXT:
        ctx.db.upsert_item(key, **fields, status="skipped",
                           note=f"this file is '{ext or 'without extension'}': mkvmerge cannot read that container, so Audiograft cannot rebuild it")
        return 0
    stale = bool(old) and old["status"] == "skipped" and "only .mkv" in (old.get("note") or "")     # skipped by an older version
    if old and not stale and old["size"] == st.st_size and int(old["mtime"] or 0) == int(st.st_mtime) and old["status"] not in ("new", "failed"):
        ctx.db.upsert_item(key, **{k: v for k, v in fields.items() if k in ("title", "path", "profile_id", "orig_lang", "arr_score")})
        return 0
    cur = media.probe(lp)
    fields.update(size=st.st_size, mtime=st.st_mtime, current=json.dumps(cur.summary()))
    missing = media.missing_requirements(cur.audio, prefs.wishes(cfg["preferences"]), fields["orig_lang"])
    reasons = [f"{r['language']} {r['feature']}" for r in missing]
    vcfg = cfg["preferences"]["video"]
    if cur.video and vcfg["codec_order"] and cur.video.get("codec") != vcfg["codec_order"][0]:
        reasons.append(f"video is {cur.video.get('codec')}, you prefer {vcfg['codec_order'][0]}")
    if cur.video:
        reasons.extend(prefs.banned_reasons(vcfg, cur.video))
    status = "wanted" if reasons else "satisfied"
    if old and old["status"] in ("queued", "running", "awaiting_approval"):
        status = old["status"]
    if old and old["size"] and not (old["size"] == st.st_size and int(old["mtime"] or 0) == int(st.st_mtime)):
        fields.update(checked=0, available=None)        # the file changed under us (e.g. Radarr upgraded it): look again
        ctx.db.add_history(key, "file_changed", "the file was replaced from outside Audiograft")
    ctx.db.upsert_item(key, **fields, status=status, wanted=", ".join(reasons), note="")
    return 1


# ================================================================== release database + candidates









def _estimate_kbps(size, duration, tracks):
    if not size or not duration:
        return None
    audio = sum(t.bitrate or media._guess_bps(t) for t in tracks)
    return max(0, int((size * 8 / duration - audio) / 1000))


def probe_release(ctx, key, item, rel_row, duration):
    """Download only the first few MB of a torrent and read its header. Returns an updated 'view'."""
    cfg = ctx.cfg()
    raw = json.loads(rel_row["raw"])
    raw["protocol"] = rel_row["protocol"]
    tag = f"audiograft-probe-{abs(hash(rel_row['guid'])) % 10**8}"
    h = None
    try:
        path, h = downloads.probe_torrent_header(cfg, raw, item, rel_row["title"], tag, cfg["search"]["probe_mb"] * 1024 * 1024)
        mi = media.probe(path, with_mediainfo=False, hdr10plus_scan=False)
        view = json.loads(rel_row["info"]) if rel_row.get("info") else {"video": {}, "audio": []}
        view = releases.apply_probe(view, mi)
        view["video"]["kbps"] = _estimate_kbps(rel_row["size"], duration, mi.audio)
        return view
    finally:
        if h:
            downloads.delete(cfg, [h])


def scan_release_full(ctx, key, item, rel_row, r):
    """Download one version completely and measure it exactly (real bytes per stream). The file is kept while this
    item is being worked on (so assembling needs no second download) and the result is stored in the release
    database, so each version is measured only once."""
    cfg = ctx.cfg()
    raw = json.loads(rel_row["raw"])
    raw["protocol"] = rel_row["protocol"]
    keep = cfg["download"]["keep_versions"]
    handle = downloads.start(cfg, raw, item, rel_row["title"], f"audiograft-scan-{abs(hash(rel_row['guid'])) % 10**8}")
    ok = False
    try:
        p = downloads.wait_done(cfg, handle, item,
                                lambda pct, txt: ctx.step(key, f"{txt} (measuring {rel_row['title'][:36]})", pct),
                                cfg["download"]["stall_minutes"] * 60, cfg["download"]["max_hours"] * 3600)
        ctx.step(key, "Measuring every track exactly")
        mi = media.probe(p, exact=True)
        view = json.loads(rel_row["info"]) if rel_row.get("info") else {"video": {}, "audio": []}
        view = releases.apply_probe(view, mi, full=True)
        if keep:
            view["cache"] = {"path": p, "handle": handle}
        ok = True
        return view
    finally:
        if not (ok and keep):
            downloads.delete(cfg, [handle])


def cache_gb(ctx, key):
    tot = 0
    for row in ctx.db.list_releases(key):
        if row.get("info") and json.loads(row["info"]).get("cache"):
            tot += (row.get("size") or 0) / GB
    return tot


def purge_cache(ctx, key, keep_guids=()):
    """Delete kept versions (except the ones named) and forget where they were."""
    handles = []
    for row in ctx.db.list_releases(key):
        if not row.get("info") or row["guid"] in keep_guids:
            continue
        view = json.loads(row["info"])
        c = view.pop("cache", None)
        if c:
            handles.append(c["handle"])
            ctx.db.set_release_info(key, row["guid"], view)
    if handles:
        downloads.delete(ctx.cfg(), handles)


def source_from_media(sid, kind, title, mi):
    return {"id": sid, "kind": kind, "title": title, "video": mi.video or {}, "tracks": mi.audio,
            "size_gb": (mi.size or 0) / GB, "duration": mi.duration}


def remux_caps(ctx, key, cur_src, P):
    """Optional size cap: a share (e.g. 50%) of the Remux versions found for this title, per resolution. The
    reference is the largest, the median or the average of the Remux sizes of the SAME resolution. {} when off."""
    rc = (P["video"].get("remux_cap") or {})
    if not rc.get("enabled"):
        return {}
    sizes = {}
    for row in ctx.db.list_releases(key):
        if not releases.is_remux(row["title"]) or not row["size"]:
            continue
        try:
            if json.loads(row["raw"] or "{}").get("fullSeason"):
                continue                          # a whole-season pack is not the size of one episode
        except ValueError:
            pass
        res = releases.parse_title(row["title"])["video"]["res"]
        sizes.setdefault(res, []).append(row["size"] / GB)
    if releases.is_remux(cur_src["title"]) and cur_src.get("size_gb"):
        sizes.setdefault((cur_src["video"] or {}).get("res"), []).append(cur_src["size_gb"])
    how = rc.get("reference", "largest")
    caps = {}
    for res, v in sizes.items():
        ref = max(v) if how == "largest" else statistics.median(v) if how == "median" else statistics.mean(v)
        caps[res] = {"cap": ref * float(rc.get("percent", 50)) / 100, "ref": ref, "n": len(v)}
    return caps


def uses_prowlarr(cfg):
    src = cfg["search"].get("source", "auto")
    have = cfg["prowlarr"]["enabled"] and cfg["prowlarr"]["url"] and cfg["prowlarr"]["api_key"]
    return bool(have and src in ("auto", "prowlarr"))


def frankenstein_scoring(cfg):
    """Predicting the Radarr/Sonarr score of the combined file needs the new file to carry a descriptive name."""
    P = cfg["preferences"]
    return bool(P.get("optimize_arr_score", True) and P.get("arr_score_weight") and cfg["after"].get("rename_to_match", True))


def search_query(item):
    t = re.sub(r"[()]", " ", item["title"])
    return re.sub(r"\s+", " ", t).strip()


def prowlarr_search_all(ctx, key, q, tv):
    """Ask every indexer separately (several at a time) so we can show a live count and skip a slow one."""
    from concurrent.futures import ThreadPoolExecutor, as_completed
    pr, S = ctx.prowlarr(), ctx.cfg()["search"]
    tmo = int(S.get("indexer_timeout", 40))
    try:
        idx = pr.indexers()
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not list Prowlarr's indexers ({e}): asking all of them in one request", "error")
        idx = []
    if not idx:
        return pr.search(q, tv=tv)
    out, answered, slow = [], 0, []
    ctx.stage(key, "prowlarr", f"1. Prowlarr: asking {len(idx)} indexers", "run", f"0/{len(idx)} answered", 0)
    pool = ThreadPoolExecutor(max_workers=8)
    futs = {pool.submit(lambda i=i: (time.time(), pr.search_one(i["id"], q, tv=tv, timeout=tmo))): i for i in idx}
    try:
        for f in as_completed(futs, timeout=tmo + 15):
            i = futs[f]
            answered += 1
            try:
                t0, res = f.result()
                out.extend(res)
                ctx.log(key, f"  {i['name']}: {len(res)} results")
            except Exception as e:  # noqa: BLE001
                slow.append(i["name"])
                ctx.log(key, f"  {i['name']}: no answer ({str(e)[:90]})", "error")
            ctx.stage(key, "prowlarr", None, "run", f"{answered}/{len(idx)} indexers answered · {len(out)} results so far",
                      int(100 * answered / len(idx)))
    except Exception:  # noqa: BLE001
        slow += [futs[f]["name"] for f in futs if not f.done()]
    pool.shutdown(wait=False, cancel_futures=True)
    if slow:
        ctx.log(key, "Skipped (too slow or failing): " + ", ".join(slow), "error")
    return out


def prowlarr_releases(ctx, key, item, a):
    """Search through Prowlarr, then ask Radarr/Sonarr to read every result: keep only those that are THIS movie or
    episode, and take their custom-format score and languages from Radarr/Sonarr. Every step is timed and shown."""
    from concurrent.futures import ThreadPoolExecutor, as_completed
    cfg = ctx.cfg()
    q = search_query(item)
    name = item["app"].capitalize()
    ctx.log(key, f"Asking Prowlarr (all indexers) for: {q}")
    t0 = time.time()
    found = prowlarr_search_all(ctx, key, q, item["app"] == "sonarr")
    ctx.stage(key, "prowlarr", None, "done", f"{len(found)} results in {time.time() - t0:.1f} s")
    ctx.log(key, f"Prowlarr returned {len(found)} results in {time.time() - t0:.1f} s")
    cap = cfg["search"].get("prowlarr_max_results", 1000)
    if cap and len(found) > cap:
        ctx.log(key, f"Only the first {cap} of {len(found)} results are read (setting 'Results read per search')")
        found = found[:cap]
    t1, total, done = time.time(), len(found), 0
    infos = {}
    ctx.stage(key, "read", f"2. {name}: reading each result (score, language)", "run", f"0/{total}", 0)
    pool = ThreadPoolExecutor(max_workers=3)
    futs = {pool.submit(ctx.parse, item["app"], r.get("title") or ""): i for i, r in enumerate(found)}
    try:
        for f in as_completed(futs, timeout=max(90, total)):
            infos[futs[f]] = f.result()
            done += 1
            if done % 5 == 0 or done == total:
                ctx.stage(key, "read", None, "run", f"{done}/{total} results read", int(100 * done / max(1, total)))
    except Exception:  # noqa: BLE001  (time limit)
        ctx.log(key, f"{name} was too slow to read all results: kept the {done} it had read", "error")
    pool.shutdown(wait=False, cancel_futures=True)
    ctx.stage(key, "read", None, "done" if done == total else "fail", f"{done}/{total} read in {time.time() - t1:.1f} s")
    ctx.log(key, f"{name} read {done}/{total} results in {time.time() - t1:.1f} s")
    out = []
    for i, r in enumerate(found):
        info = infos.get(i)
        if not info or not a.is_same_item(info, item):
            continue
        r["prowlarr"] = True
        r["customFormatScore"] = info["score"] or 0
        r["customFormats"] = [{"name": n} for n in info["formats"]]
        r["languages"] = info["languages"]
        r["rejections"] = []
        r["fullSeason"] = item["app"] == "sonarr" and len((info["match"] or {}).get("episodes") or []) > 1
        out.append(r)
    ctx.stage(key, "match", f"3. Keeping the ones that are this {'movie' if item['app'] == 'radarr' else 'episode'}", "done",
              f"{len(out)} of {total}")
    ctx.log(key, f"{len(out)} of them are this {'movie' if item['app'] == 'radarr' else 'episode'} (according to {name})")
    return out


def make_scorer(ctx, item):
    """scorer(source, tracks) -> (predicted Radarr/Sonarr score | None, release-style name of the combined file)."""
    def scorer(src, tracks):
        title = titles.compose_title(src["title"], [{"cls": t.cls, "channels": t.channels, "bitrate": t.bitrate} for t in tracks])
        info = ctx.parse(item["app"], title)
        return (info["score"] if info and info.get("score") is not None else None), title
    return scorer


MUX_EXT = (".mkv", ".mp4", ".m4v", ".mov", ".avi", ".ts", ".m2ts")     # containers mkvmerge reads; the result is always .mkv


def with_heartbeat(ctx, key, label, fn, expect=120):
    """Run fn() (one long blocking call) while the item's step shows the elapsed time and a moving bar."""
    import threading
    stop, t0 = threading.Event(), time.time()

    def beat():
        while not stop.wait(2):
            el = int(time.time() - t0)
            try:
                ctx.step(key, f"{label} ({el} s)", min(95, int(100 * el / expect)))
            except Exception:  # noqa: BLE001
                return
    th = threading.Thread(target=beat, daemon=True)
    th.start()
    try:
        return fn()
    finally:
        stop.set()
        th.join(timeout=3)


def candidates_for(ctx, key, item, cur, orig, failed, real, names_only=False):
    """Ask Radarr/Sonarr, store everything in the release database, return planner sources."""
    cfg = ctx.cfg()
    P, S = cfg["preferences"], cfg["search"]
    a = ctx.arr(item["app"])
    if key in ctx.rel_cache:
        rels = ctx.rel_cache[key]                       # already searched a moment ago (name check)
    elif uses_prowlarr(cfg):
        ctx.step(key, "Searching through Prowlarr")
        rels = prowlarr_releases(ctx, key, item, a)
    else:
        ctx.step(key, "Asking indexers through " + item["app"].capitalize())
        rels = with_heartbeat(ctx, key, "Asking indexers through " + item["app"].capitalize(), lambda: a.releases(item), 120)
    ctx.rel_cache[key] = rels
    order = downloads.usable_protocols(cfg, a, item)
    allowed, pref = set(order), (order[0] if order else None)
    if not order:
        raise Skip("enable SABnzbd and/or qBittorrent in the settings first")
    ctx.log(key, "Download order: " + " > ".join(order))
    minscore = a.min_format_score(item["profile_id"]) if S["respect_profile_min_score"] and item.get("profile_id") else None
    if frankenstein_scoring(cfg):
        minscore = None        # a low-scoring version may still become a good file once its audio is replaced:
                               # the score is checked on the combined file instead (see the planner)
    ctx.log(key, f"{len(rels)} releases found by the indexers")
    for r in rels:
        ctx.db.save_release(key, r)
    rows = {r["guid"]: r for r in ctx.db.list_releases(key)}
    keep, order = [], []
    for r in rels:
        g = r["guid"]
        proto = r.get("protocol")
        if g in failed or g in real or proto not in allowed or not (r.get("downloadUrl") or r.get("magnetUrl")):
            continue
        if proto == "usenet" and r.get("fullSeason"):
            continue                      # an NZB cannot be limited to one episode

        rej = " ".join(r.get("rejections") or []).lower()
        if "blocklist" in rej or "blacklist" in rej:
            continue
        if proto == "torrent" and (r.get("seeders") or 0) < S["min_seeders"]:
            continue
        if minscore is not None and (r.get("customFormatScore") or 0) < minscore:
            continue
        size_gb = (r.get("size") or 0) / GB
        if not r.get("fullSeason"):
            ok, _ = prefs.video_ok_for_release(P, {"video": {}}, size_gb)
            if not ok:
                continue
        row = rows[g]
        if row.get("info"):
            view = json.loads(row["info"])
        else:
            view = releases.parse_title(r["title"], r.get("languages"), orig,
                                        [c.get("name", "") for c in r.get("customFormats") or []])
            ctx.db.set_release_info(key, g, view)
        if prefs.banned_reasons(P["video"], view["video"]):
            continue                      # uses something on your banned list
        keep.append((r, row, view))
    # look inside the most promising ones (first MB only) to replace name-based guesses
    def quick(v):
        return prefs.score(P, orig, v[2]["video"], releases.view_to_tracks(v[2]), strict=False)[1] + (v[0].get("customFormatScore") or 0) / 1000
    keep.sort(key=quick, reverse=True)
    mode = "none" if names_only else S.get("probe_mode", "none")
    verify_usenet = (S.get("verify_protocol", "usenet") == "usenet"
                     and bool(cfg["sabnzbd"]["enabled"] and cfg["sabnzbd"]["url"] and cfg["sabnzbd"]["api_key"]))
    if mode != "none":
        limit = S["full_scan_max"] if mode == "full" else S["probe_top_n"]
        level = 2 if mode == "full" else 1
        done = 0
        for i, (r, row, view) in enumerate(keep):
            if done >= limit:
                break
            if (row.get("probed") or 0) >= level or (mode == "header" and r.get("protocol") != "torrent"):
                continue
            if mode == "full" and verify_usenet and r.get("protocol") != "usenet":
                continue                  # torrents are judged by name; only the (fast) Usenet versions are downloaded to check
            if mode == "full" and cfg["download"]["cache_max_gb"] and cache_gb(ctx, key) >= cfg["download"]["cache_max_gb"]:
                ctx.log(key, f"Kept-versions limit reached ({cfg['download']['cache_max_gb']} GB): not measuring more versions", "warning")
                break
            ctx.step(key, f"{'Measuring' if mode == 'full' else 'Looking inside'} version {done + 1}/{limit}")
            try:
                if mode == "full":
                    nv = scan_release_full(ctx, key, item, row, r)
                else:
                    nv = probe_release(ctx, key, item, row, cur.duration)
                if mode == "full":
                    mm = releases.mismatch(view, nv)
                    if mm:
                        nv["mismatch"] = mm
                        ctx.log(key, f"  the name of '{r['title'][:50]}' does not match its content ({'; '.join(mm)}): "
                                     "the real content is used", "warning")
                ctx.db.set_release_info(key, r["guid"], nv, probed=level)
                keep[i] = (r, row, nv)
                ctx.log(key, f"  {r['title'][:70]}: {nv['video']['codec']} {nv['video'].get('res')} {nv['video'].get('hdr')} "
                             f"{nv['video'].get('kbps')} kb/s, " + ", ".join(
                                 f"{a['lang']} {a['cls']}" for a in nv["audio"]))
            except Exception as e:  # noqa: BLE001
                ctx.log(key, f"  could not analyse '{r['title'][:50]}': {e}", "warning")
                ctx.db.set_release_info(key, r["guid"], view, probed=level)
            done += 1
    out = []
    for r, row, view in keep[: S["max_candidates"] * 3]:
        c = view.get("cache")
        if c and not os.path.exists(c["path"]):          # someone deleted it: it is only measured, not on disk
            view.pop("cache")
            c = None
        out.append({"id": r["guid"], "kind": "release", "title": r["title"], "video": view["video"],
                    "cache": c, "cached": bool(c),
                    "tracks": releases.view_to_tracks(view), "size_gb": (r.get("size") or 0) / GB, "raw": r,
                    "penalty": 0.0 if r.get("protocol") == pref else 0.3})
    return out


# ================================================================== process (find + prepare)
def available_summary(cur_src, plan, cands, n_releases):
    """What would be gained for this file, in a few typed lines (shown in the library and kept in the database)."""
    V = next((c for c in cands if c["id"] == plan["video_source"]), cur_src)
    cv, nv = cur_src["video"], V["video"]
    gains = []
    for f, label in (("edition", "cut"), ("res", "resolution"), ("hdr", "HDR"), ("codec", "codec")):
        if nv.get(f) and nv.get(f) != cv.get(f):
            gains.append({"k": "video", "t": f"{label}: {cv.get(f) or '?'} -> {nv.get(f)}"})
    pretty = lambda c: media.PRETTY.get(c, c)           # noqa: E731
    have = {(t.lang, t.cls) for t in cur_src["tracks"]}
    langs_have = {t.lang for t in cur_src["tracks"]}
    for a in plan.get("final_audio", []):
        if a.get("lang") in langs_have and (a.get("lang"), a["cls"]) not in have:
            gains.append({"k": "audio", "t": f"+ {a.get('lang')} {pretty(a['cls'])}"
                          + (" (lossless)" if a["cls"] in media.LOSSLESS else "")})
        elif a.get("lang") not in langs_have and a.get("lang") not in (None, "und"):
            gains.append({"k": "lang", "t": f"+ language {a.get('lang')} ({pretty(a['cls'])})"})
    rank = prefs.CLASS_RANK
    cur_best = max((rank.get(t.cls, 0) for t in cur_src["tracks"]), default=0)
    new_best = max((rank.get(a["cls"], 0) for a in plan.get("final_audio", [])), default=0)
    if new_best > cur_best and not any(g["k"] == "audio" for g in gains):
        best = max(plan["final_audio"], key=lambda a: rank.get(a["cls"], 0))["cls"]
        gains.append({"k": "audio", "t": "better audio: " + pretty(best)})
    sc, sc0 = plan.get("arr_score"), plan.get("arr_score_cur")
    if sc is not None and sc0 is not None and sc != sc0:
        gains.append({"k": "score", "t": f"score {sc0} -> {sc}"})
    seen = {}
    for c in [cur_src] + list(cands):
        v = c.get("video") or {}
        k = (v.get("codec") or "?", v.get("res") or "?", v.get("hdr") or "sdr")
        e = seen.setdefault(k, {"codec": k[0], "res": k[1], "hdr": k[2], "n": 0, "kbps": 0, "now": False})
        e["n"] += 0 if c is cur_src else 1
        e["now"] = e["now"] or c is cur_src
        e["kbps"] = max(e["kbps"], int(v.get("kbps") or 0))
    seen_list = sorted(seen.values(), key=lambda e: (-e["n"], e["codec"]))[:10]
    return {"text": "; ".join(g["t"] for g in gains) or "a better combination of tracks", "gains": gains, "seen": seen_list,
            "releases": n_releases, "ts": time.time(), "to_title": V.get("title"),
            "to_video": {k: nv.get(k) for k in ("codec", "res", "hdr", "edition", "kbps")},
            "to_audio": [{"lang": a.get("lang"), "cls": a["cls"], "channels": a.get("channels"), "bitrate": a.get("bitrate"),
                          "new": (a.get("lang"), a["cls"]) not in have} for a in plan.get("final_audio", [])],
            "est_size_gb": plan.get("est_size_gb"), "n_found": n_releases,
            "score_new": plan["score_new"], "score_cur": plan["score_cur"],
            "arr_score": sc, "arr_score_cur": sc0}


def process_item(ctx, key):
    db, cfg = ctx.db, ctx.cfg()
    item = db.get_item(key)
    if not item:
        return
    ctx.rel_cache.pop(key, None)
    ctx.stages[key] = []
    P = effective_prefs(ctx, item)
    db.update_item(key, status="running", note="", progress=0)
    path = local_path(cfg, item["path"])
    if not os.path.exists(path):
        raise Skip("file not found - check path mapping")
    cur = media.probe(path)
    orig = item["orig_lang"] or "und"
    cur_src = source_from_media("existing", "existing", os.path.splitext(os.path.basename(path))[0], cur)
    scorer = minscore = None
    weight = P.get("arr_score_weight") or 0
    if weight and frankenstein_scoring(cfg):
        scorer = make_scorer(ctx, item)
        if cfg["search"]["respect_profile_min_score"] and item.get("profile_id"):
            try:
                minscore = ctx.arr(item["app"]).min_format_score(item["profile_id"])
            except Exception:  # noqa: BLE001
                minscore = None
    failed = db.tried_guids(key)
    real = {}      # guid -> {'path','hash','mi'}
    dl_failures = 0
    try:
        for loop in range(cfg["search"]["max_candidates"] * 2 + 3):
            if loop == 0 and cfg["search"].get("precheck_names", True):
                # step 1: only the release NAMES, like Radarr/Sonarr do. Nothing is downloaded or opened.
                cands = candidates_for(ctx, key, item, cur, orig, failed, real, names_only=True)
                p0, why0 = prefs.plan(P, orig, cur_src, cands, scorer=scorer, arr_weight=weight if scorer else 0,
                                      size_caps=remux_caps(ctx, key, cur_src, P), min_score=minscore,
                                      no_lower=cfg["after"].get("require_score_not_lower", True))
                n_rel = len(ctx.rel_cache.get(key) or [])
                db.update_item(key, last_names=time.time())
                if not p0:
                    db.add_history(key, "checked_names", f"{n_rel} versions seen, nothing better: {why0}")
                    raise UpToDate(why0)
                av = available_summary(cur_src, p0, cands, n_rel)
                db.update_item(key, available=json.dumps(av))
                db.add_history(key, "upgrade_possible", f"{av['text']} (from names; {n_rel} versions seen)")
                ctx.log(key, "By the names, an upgrade looks possible (" + av["text"] + "): looking at the versions in detail")
                if cfg["search"].get("probe_mode", "none") != "none":
                    cands = candidates_for(ctx, key, item, cur, orig, failed, real)
            elif loop == 0:
                cands = candidates_for(ctx, key, item, cur, orig, failed, real)
            failed = db.tried_guids(key)
            cands = [c for c in cands if c["id"] not in failed]
            for g, rl in real.items():                         # downloaded versions are known for real now
                cands = [c for c in cands if c["id"] != g] + [rl["src"]]
            caps = remux_caps(ctx, key, cur_src, P)
            if caps and loop == 0:
                ctx.log(key, "Size cap: " + "; ".join(
                    f"{res} {c['cap']:.1f} GB ({P['video']['remux_cap']['percent']}% of {c['ref']:.1f} GB, "
                    f"{P['video']['remux_cap'].get('reference', 'largest')} of {c['n']} remux)" for res, c in caps.items()))
            plan, why = prefs.plan(P, orig, cur_src, cands, scorer=scorer, arr_weight=weight if scorer else 0,
                                   size_caps=caps,
                                   min_score=minscore, no_lower=cfg["after"].get("require_score_not_lower", True))
            if not plan:
                raise Skip(why)
            ctx.log(key, f"Best combination: video from {_name(plan['video_source'], cands)}, "
                         f"score {plan['score_new']} (now {plan['score_cur']}), about {plan.get('est_size_gb')} GB"
                         + (f" (cap {plan['size_cap_gb']} GB)" if plan.get("size_cap_gb") else ""))
            if plan.get("arr_score") is not None:
                ctx.log(key, f"  predicted {item['app'].capitalize()} score of the combined file: {plan['arr_score']}"
                             f" (current file: {plan.get('arr_score_cur')})")
            need = [s for s in {plan["video_source"], *[d["source"] for d in plan["donors"]]}
                    if s != "existing" and s not in real]
            if need:
                g = need[0]
                c = next(c for c in cands if c["id"] == g)
                try:
                    real[g] = download_source(ctx, key, item, c, cur)
                except Skip as e:
                    ctx.log(key, f"Skipping '{c['title'][:60]}': {e}", "warning")
                    db.add_attempt(key, g, c["title"], "failed", str(e))
                    db.add_history(key, "download_failed", f"{c['title'][:80]}: {e} (this version is ignored from now on)")
                    db.mark_release(key, g, "failed")
                    failed.add(g)
                    dl_failures += 1
                continue
            result = align_and_plan(ctx, key, item, plan, cur, cur_src, cands, real, orig, path)
            if result == "retry":
                continue
            db.update_item(key, plan=json.dumps(result), progress=100, last_detail=time.time(),
                           available=json.dumps(available_summary(cur_src, plan, cands, len(ctx.rel_cache.get(key) or []))))
            db.add_history(key, "checked_detail", "a plan was prepared")
            if not cfg["after"].get("keep_unused_versions"):
                purge_cache(ctx, key, keep_guids={d["guid"] for d in result["downloads"]})
            if cfg["mode"] == "auto":
                ctx.log(key, "Automatic mode: applying now")
                finalize(ctx, key)
            else:
                db.update_item(key, status="awaiting_approval", step="Waiting for your approval")
                ctx.log(key, "Ready - waiting for your approval in the web page")
            return
        raise Skip("no suitable version found after several attempts")
    except Exception as e:
        cleanup(ctx, [r["handle"] for r in real.values()])
        purge_cache(ctx, key)
        raise
    finally:
        ctx.rel_cache.pop(key, None)


def _name(sid, cands):
    if sid == "existing":
        return "your current file"
    return next((c["title"][:60] for c in cands if c["id"] == sid), sid)


def download_source(ctx, key, item, cand, cur):
    cfg = ctx.cfg()
    c = cand.get("cache")
    if c and os.path.exists(c["path"]):
        ctx.log(key, f"Using the copy already downloaded: '{cand['title'][:70]}'")
        mi = media.probe(c["path"], exact=True)
        src = source_from_media(cand["id"], "release", cand["title"], mi)
        src["penalty"], src["cached"] = cand.get("penalty", 0), True
        return {"path": c["path"], "handle": c["handle"], "mi": mi, "src": src}
    proto = cand["raw"].get("protocol")
    ctx.log(key, f"Downloading '{cand['title'][:70]}' ({cand['size_gb']:.1f} GB, {proto})")
    tag = f"audiograft-{key}-{int(time.time())}"
    try:
        handle = downloads.start(cfg, cand["raw"], item, cand["title"], tag)
    except Exception as e:  # noqa: BLE001
        raise Skip(f"could not start the download: {e}")
    try:
        p = downloads.wait_done(cfg, handle, item, lambda pct, txt: ctx.step(key, f"{txt} ({cand['title'][:40]})", pct),
                                cfg["download"]["stall_minutes"] * 60, cfg["download"]["max_hours"] * 3600)
    except Exception as e:  # noqa: BLE001
        downloads.delete(cfg, [handle])
        raise Skip(str(e))
    ctx.step(key, "Analysing the download")
    mi = media.probe(p, exact=True)
    # the downloaded file is the truth: Atmos/DTS:X flags, real tracks, real bitrate
    src = source_from_media(cand["id"], "release", cand["title"], mi)
    src["penalty"] = cand.get("penalty", 0)
    ctx.log(key, "  really contains: " + ", ".join(t.label() for t in mi.audio))
    return {"path": p, "handle": handle, "mi": mi, "src": src}


def pick_ref(base_tracks, donor_tracks, orig):
    langs_order = [orig] + [t.lang for t in base_tracks]
    for lg in langs_order:
        b = [t for t in base_tracks if t.lang == lg or (t.lang == "und" and lg == orig)]
        d = [t for t in donor_tracks if t.lang == lg or (t.lang == "und" and lg == orig)]
        if b and d:
            return b[0], d[0]
    return (base_tracks[0], donor_tracks[0]) if base_tracks and donor_tracks else (None, None)


def align_and_plan(ctx, key, item, plan, cur, cur_src, cands, real, orig, cur_path):
    cfg = ctx.cfg()
    C = cfg["checks"]

    def src_path(sid):
        return cur_path if sid == "existing" else real[sid]["path"]

    def src_mi(sid):
        return cur if sid == "existing" else real[sid]["mi"]

    base_id = plan["video_source"]
    base_mi = src_mi(base_id)
    donors_out = []
    for d in plan["donors"]:
        dmi = src_mi(d["source"])
        bt, dt = pick_ref(base_mi.audio, dmi.audio, orig)
        if not bt or not dt:
            _fail(ctx, key, d["source"], cands, "no audio track to compare with")
            return "retry"
        ctx.step(key, "Checking that the sound lines up", 0)
        res = sync.measure(src_path(base_id), bt.ordinal, src_path(d["source"]), dt.ordinal, base_mi.duration,
                           dmi.duration, max_shift=C["max_shift_s"], tol_ms=C["sync_tolerance_ms"],
                           progress=lambda p: ctx.step(key, "Checking that the sound lines up", p))
        title = _name(d["source"], cands)
        if not res["ok"]:
            ctx.log(key, f"'{title}' does not match: {res['reason']} -> trying another version", "warning")
            victim = d["source"] if d["source"] != "existing" else base_id
            _fail(ctx, key, victim, cands, res["reason"])
            if victim in real:
                cleanup(ctx, [real[victim]["handle"]])
                real.pop(victim)
            return "retry"
        ctx.log(key, f"'{title}' lines up (delay {res['delay_ms']} ms, {res['confidence']:.2f} match, "
                     f"{len(res['points'])} checkpoints)")
        tracks = [{"ordinal": o, "delay_ms": res["delay_ms"], "scale": res.get("scale"), "lang": dmi.audio[o].lang,
                   "cls": dmi.audio[o].cls, "name": dmi.audio[o].label()} for o in d["tracks"]]
        donors_out.append({"id": d["source"], "path": src_path(d["source"]), "tracks": tracks,
                           "ref": [bt.ordinal, dt.ordinal], "sync": res})
    # when we also change the video source, the base must carry the same film as the old file
    if base_id != "existing":
        ctx.log(key, "Video comes from another version; embedded subtitles/chapters of the old file are not kept")
    keep = plan["keep_base_tracks"]
    st = os.stat(cur_path)
    exp = explain(plan, base_id, base_mi, donors_out, cands, keep, cur_src)
    for l in exp:
        ctx.log(key, "  " + l)
    return {"base": {"id": base_id, "path": src_path(base_id)}, "keep": keep, "donors": donors_out,
            "downloads": [{"guid": g, "handle": r["handle"]} for g, r in real.items()],
            "target_size": st.st_size, "target_mtime": st.st_mtime, "explain": exp,
            "score_new": plan["score_new"], "score_cur": plan["score_cur"],
            "order": plan.get("order"), "arr_score": plan.get("arr_score"), "arr_score_cur": plan.get("arr_score_cur"),
            "new_title": titles.compose_title(plan["base_title"], plan["final_audio"])}


def explain(plan, base_id, base_mi, donors, cands, keep, cur_src):
    v = base_mi.video or {}
    out = [f"Video: {v.get('codec')} {v.get('res')} {v.get('hdr')} ~{v.get('kbps')} kb/s from {_name(base_id, cands)}"]
    out.append("Audio kept: " + (", ".join(base_mi.audio[o].label() for o in keep) or "none"))
    for d in donors:
        out.append(f"Audio added from {_name(d['id'], cands)}: " + ", ".join(t["name"] for t in d["tracks"])
                   + f" (delay {d['sync']['delay_ms']} ms)")
    if plan["drop"]:
        out.append("Audio removed: " + ", ".join(base_mi.audio[o].label() for o in plan["drop"]))
    return out


def _fail(ctx, key, sid, cands, reason):
    if sid == "existing":
        return
    ctx.db.add_attempt(key, sid, _name(sid, cands), "failed", reason)


def cleanup(ctx, handles):
    downloads.delete(ctx.cfg(), handles)


# ================================================================== finalize (assemble, verify, replace)
def finalize(ctx, key):
    db, cfg = ctx.db, ctx.cfg()
    C = cfg["checks"]
    item = db.get_item(key)
    plan = json.loads(item["plan"])
    target = local_path(cfg, item["path"])
    st = os.stat(target)
    if st.st_size != plan["target_size"] or abs(st.st_mtime - plan["target_mtime"]) > 1:
        raise Skip("the file changed since the plan was made - search again")
    db.update_item(key, status="running", progress=0)
    before = _arr_view(ctx, item)
    if cfg["after"].get("require_score_not_lower", True) and frankenstein_scoring(cfg) and plan.get("new_title") \
            and before.get("score") is not None:
        info = ctx.parse(item["app"], plan["new_title"])
        if info and info.get("score") is not None and info["score"] < before["score"]:
            raise Skip(f"the new file would be rated {info['score']} by {item['app'].capitalize()}, lower than the "
                       f"current {before['score']}: nothing was changed")
    local_tmp = target + ".audiograft-tmp"
    work = (cfg["after"].get("work_dir") or "").strip()
    if work:
        os.makedirs(work, exist_ok=True)
        tmp = os.path.join(work, f"{key}.audiograft-tmp.mkv")
    else:
        tmp = local_tmp
    base_path = plan["base"]["path"]
    try:
        need = os.path.getsize(base_path) * 1.05 + (1 << 30)
        if shutil.disk_usage(os.path.dirname(target)).free < need:
            raise Skip("not enough free disk space next to the file")
        if work and shutil.disk_usage(work).free < need:
            raise Skip(f"not enough free disk space in the work folder {work}")
        ctx.step(key, "Assembling the new file", 0)
        donors = []
        for d in plan["donors"]:
            ids = mux.audio_ids(d["path"])
            donors.append({"path": d["path"], "ids": [ids[t["ordinal"]] for t in d["tracks"]],
                           "delay_ms": [t["delay_ms"] for t in d["tracks"]], "scale": d["tracks"][0].get("scale"),
                           "lang": [t["lang"] for t in d["tracks"]], "name": [t["name"] for t in d["tracks"]]})
        base_total = len(media.probe(base_path, with_mediainfo=False, hdr10plus_scan=False).audio)
        keep = None if len(plan["keep"]) == base_total and plan["keep"] == list(range(base_total)) else plan["keep"]
        order = None
        if plan.get("order"):
            bids = mux.audio_ids(base_path)
            dpos = {d["id"]: n for n, d in enumerate(plan["donors"])}
            dtr = {d["id"]: {t["ordinal"]: donors[n]["ids"][i] for i, t in enumerate(d["tracks"])}
                   for n, d in enumerate(plan["donors"])}
            order = []
            for o in plan["order"]:
                if o["src"] == plan["base"]["id"]:
                    order.append((0, bids[o["ordinal"]]))
                elif o["src"] in dpos:
                    order.append((dpos[o["src"]] + 1, dtr[o["src"]][o["ordinal"]]))
        cmd = mux.build_command(tmp, base_path, keep, donors, order)
        code, warns = mux.run(cmd, progress=lambda p: ctx.step(key, "Assembling the new file", p))
        for w in warns:
            ctx.log(key, "mkvmerge: " + w, "warning")
        verify(ctx, key, plan, base_path, tmp, C, cfg)
        ctx.step(key, "Replacing the file", 100)
        new_target = None
        if cfg["after"].get("rename_to_match", True) and plan.get("new_title"):
            cand = os.path.join(os.path.dirname(target), plan["new_title"] + ".mkv")
            if (os.path.basename(cand) != os.path.basename(target) and not os.path.exists(cand)
                    and len(os.path.basename(cand).encode()) <= 240):
                new_target = cand
        if new_target is None and not target.lower().endswith(".mkv"):      # .mp4/.avi/... become .mkv
            cand = os.path.splitext(target)[0] + ".mkv"
            if not os.path.exists(cand):
                new_target = cand
                ctx.log(key, f"The file is {os.path.splitext(target)[1]}: the improved version is saved as .mkv")
        final_path = replace(ctx, key, target, tmp, cfg, new_target,
                             force_backup=cfg["after"].get("require_score_not_lower", True))
        if final_path != target:
            ctx.log(key, f"New file name: {os.path.basename(final_path)}")
    except BaseException:
        if cfg["after"]["delete_donor"]:
            cleanup(ctx, [d["handle"] for d in plan["downloads"]])
            purge_cache(ctx, key)
        raise
    finally:
        for leftover in {tmp, local_tmp}:
            if os.path.exists(leftover):
                try:
                    os.remove(leftover)
                except OSError:
                    pass
    cleanup_donors = cfg["after"]["delete_donor"]
    if cleanup_donors:
        cleanup(ctx, [d["handle"] for d in plan["downloads"]])
        purge_cache(ctx, key)
    arr_path = item["path"]
    if final_path != target:
        sep = "\\" if "\\" in arr_path and "/" not in arr_path else "/"
        arr_path = arr_path.rsplit(sep, 1)[0] + sep + os.path.basename(final_path)
    renamed = arr_path if final_path != target else None
    after = notify(ctx, key, item, cfg, final_path, before, new_arr_path=renamed, protect=False)
    backup = ctx.backups.pop(key, None)
    b, n = before.get("score"), (after or {}).get("score")
    if cfg["after"].get("require_score_not_lower", True) and backup and b is not None and n is not None and n < b:
        revert_swap(ctx, key, item, final_path, target, backup)
        raise Skip(f"{item['app'].capitalize()} rates the new file {n}, lower than the original {b}: the original file was put back")
    if backup and not cfg["after"]["keep_backup"]:
        try:
            os.remove(backup)
            ctx.db.del_backup(backup)
        except OSError:
            pass
    if after is not None:
        protect_after_swap(ctx, key, item, cfg, ctx.arr(item["app"]), before, renamed, after=after)
    archive_copy(ctx, key, final_path)
    new = media.probe(final_path)
    db.add_history(key, "modified", "; ".join(plan["explain"][:3]) + (f" | score {b} -> {n}" if b is not None and n is not None else ""))
    db.update_item(key, last_modified=time.time(), checked=time.time(), last_detail=time.time(), available=None,
                   fail_count=0)
    db.update_item(key, status="done", step="Done", progress=100, size=os.path.getsize(final_path),
                   mtime=os.path.getmtime(final_path), current=json.dumps(new.summary()), plan=None, path=arr_path,
                   note="Updated: " + "; ".join(plan["explain"][:3]))
    db.clear_attempts(key)
    ctx.log(key, "Done. New file in place and verified.")


def verify(ctx, key, plan, base_path, tmp, C, cfg):
    ctx.step(key, "Verifying the result", 0)
    base = media.probe(base_path)
    new = media.probe(tmp)
    problems = []
    if media.video_signature(base.video) != media.video_signature(new.video):
        problems.append("video properties changed (Dolby Vision / HDR10+ / format)")
    if (base.n_sub, base.n_attach, base.n_chapters) != (new.n_sub, new.n_attach, new.n_chapters):
        problems.append("subtitles/chapters/attachments differ")
    keep = plan["keep"]
    n_added = sum(len(d["tracks"]) for d in plan["donors"])
    if len(new.audio) != len(keep) + n_added:
        problems.append(f"expected {len(keep) + n_added} audio tracks, found {len(new.audio)}")
    else:
        for i, o in enumerate(keep):
            if (new.audio[i].cls, new.audio[i].lang) != (base.audio[o].cls, base.audio[o].lang):
                problems.append(f"kept track {o} changed")
        j = len(keep)
        for d in plan["donors"]:
            for t in d["tracks"]:
                if new.audio[j].cls != t["cls"]:
                    problems.append(f"added track '{t['name']}' became {new.audio[j].cls} (Atmos/DTS:X lost?)")
                j += 1
    if C["verify_video_hash"] and not problems:
        ctx.step(key, "Verifying the video is bit-for-bit identical", 20)
        if media.stream_md5(base_path, "v", 0) != media.stream_md5(tmp, "v", 0):
            problems.append("video data is not identical")
    if not problems:
        ctx.step(key, "Verifying the added audio is bit-for-bit identical", 60)
        j = len(keep)
        for d in plan["donors"]:
            mkv_donor = d["path"].lower().endswith(".mkv")
            for t in d["tracks"]:
                same = media.stream_md5(d["path"], "a", t["ordinal"]) == media.stream_md5(tmp, "a", j)
                if not same:
                    msg = f"added audio '{t['name']}' is not identical to the source"
                    (problems if mkv_donor else []).append(msg)
                    if not mkv_donor:
                        ctx.log(key, msg + " (different container, usually harmless)", "warning")
                j += 1
    if not problems:
        ctx.step(key, "Verifying sound alignment in the new file", 85)
        j = len(keep)
        for d in plan["donors"]:
            base_ref = keep.index(d["ref"][0]) if d["ref"][0] in keep else None
            for _ in d["tracks"]:
                if base_ref is not None:
                    ok, msg = sync.check_aligned(tmp, base_ref, j, new.duration, tol_ms=C["sync_tolerance_ms"])
                    if not ok:
                        problems.append(msg)
                j += 1
    if problems:
        for p in problems:
            ctx.log(key, "VERIFICATION FAILED: " + p, "error")
        raise Skip("verification failed - your original file was NOT touched")
    ctx.log(key, "Verified: video identical, audio identical, sound aligned, Dolby Vision/HDR10+/Atmos flags preserved")


def replace(ctx, key, target, tmp, cfg, new_target=None, force_backup=False):
    """Swap in the new file (the old one becomes a backup). With new_target the new file gets a different name.
    -> the final path."""
    final = new_target or target
    st = os.stat(target)
    shutil.copymode(target, tmp)
    try:
        os.chown(tmp, st.st_uid, st.st_gid)
    except OSError:
        pass
    after = cfg["after"]
    backup = None
    try:
        same_fs = os.stat(os.path.dirname(tmp)).st_dev == os.stat(os.path.dirname(final)).st_dev
    except OSError:
        same_fs = True
    if not same_fs:
        # assembled in a work folder on another disk: copy it next to the target first (the original is untouched
        # until the copy is complete), then the swap itself is an instant rename
        local = final + ".audiograft-tmp"
        shutil.copyfile(tmp, local)
        shutil.copymode(target, local)
        os.remove(tmp)
        tmp = local
    if after["keep_backup"] or force_backup:
        if after["keep_backup"] and after["backup_dir"]:       # a temporary safety copy always stays next to the file (instant rename)
            os.makedirs(after["backup_dir"], exist_ok=True)
            backup = os.path.join(after["backup_dir"], f"{key}-{os.path.basename(target)}")
        else:
            backup = target + ".audiograft-bak"
        shutil.move(target, backup)
        ctx.db.add_backup(backup)
    else:
        os.rename(target, target + ".audiograft-old")
    try:
        os.replace(tmp, final)
    except OSError:
        if backup:
            shutil.move(backup, target)
        else:
            os.rename(target + ".audiograft-old", target)
        raise
    if not backup:
        os.remove(target + ".audiograft-old")
    else:
        ctx.backups[key] = backup
    return final


def archive_copy(ctx, key, final_path):
    """Optional: keep a copy of the file Audiograft assembled (it does not exist online) on a big disk."""
    d = (ctx.cfg()["after"].get("archive_dir") or "").strip()
    if not d:
        return
    try:
        os.makedirs(d, exist_ok=True)
        dest = os.path.join(d, os.path.basename(final_path))
        if shutil.disk_usage(d).free < os.path.getsize(final_path) * 1.02 + (1 << 30):
            raise OSError("not enough free space in the archive folder")
        shutil.copy2(final_path, dest + ".part")
        os.replace(dest + ".part", dest)
        ctx.db.add_history(key, "archived", dest)
        ctx.log(key, f"Copy of the new file kept in the archive folder: {dest}")
    except OSError as e:
        ctx.log(key, f"Could not archive a copy of the new file: {e} (the new file itself is in place)", "warning")


def _arr_view(ctx, item):
    try:
        return ctx.arr(item["app"]).file_score(item)
    except Exception:  # noqa: BLE001
        return {"score": None, "cutoff_not_met": None, "quality": None}


def notify(ctx, key, item, cfg, target, before=None, new_arr_path=None, protect=True):
    """Ask Radarr/Sonarr to rescan; -> their rating of the file afterwards (or None if it cannot be read)."""
    a = ctx.arr(item["app"])
    after = None
    try:
        st = a.wait_command(a.rescan(item))
        ctx.log(key, f"Asked {item['app'].capitalize()} to rescan ({st or 'no answer yet'})")
        after = a.file_score(item, path=new_arr_path)
        if protect:
            protect_after_swap(ctx, key, item, cfg, a, before or {}, new_arr_path, after=after)
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not notify {item['app']}: {e}", "warning")
    t = cfg["tdarr"]
    lib = (t.get("library_movies") if item["app"] == "radarr" else t.get("library_tv")) or t.get("library_id")
    if t["enabled"] and t["url"] and lib:
        try:
            requests.post(t["url"].rstrip("/") + "/api/v2/scan-files", timeout=30, json={"data": {"scanConfig": {
                "dbID": lib, "arrayOrPath": [os.path.dirname(item["path"])], "mode": "scanFindNew"}}})
            ctx.log(key, "Asked Tdarr to scan the folder")
        except Exception as e:  # noqa: BLE001
            ctx.log(key, f"Could not notify Tdarr: {e}", "warning")
    return after


def revert_swap(ctx, key, item, final_path, target, backup):
    """Put the original file back (Radarr/Sonarr rated the new one lower) and tell them."""
    try:
        if os.path.exists(final_path):
            os.remove(final_path)
        shutil.move(backup, target)
        ctx.db.del_backup(backup)
        ctx.log(key, "The original file was put back", "warning")
        a = ctx.arr(item["app"])
        a.wait_command(a.rescan(item))
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not fully put the original back: {e}. Backup: {backup}", "error")
    ctx.db.update_item(key, path=item["path"])


def protect_after_swap(ctx, key, item, cfg, a, before, new_arr_path=None, after=None):
    """Radarr/Sonarr re-rate the file after a rescan. If the new file would be rated worse than the old one (or below
    your profile's minimum), they could search for an 'upgrade' and replace it. We stop that by un-monitoring the item
    and tagging it 'audiograft'. Modes: auto (only when the rating dropped or cannot be read), always, never."""
    mode = cfg["after"].get("protect", "auto")
    if mode == "never":
        return
    after = after if after is not None else a.file_score(item, path=new_arr_path)
    minscore = a.min_format_score(item["profile_id"]) if item.get("profile_id") else 0
    try:
        prof = ctx.profile_summary(item["app"], item["profile_id"]) if item.get("profile_id") else {}
    except Exception:  # noqa: BLE001
        prof = {}
    cutoff, upgrades = prof.get("cutoff_score") or 0, prof.get("upgrade_allowed", True)
    b, n = before.get("score"), after.get("score")
    reason = None
    if mode == "always":
        reason = "protection set to always"
    elif n is None:
        reason = "could not read the new rating from " + item["app"].capitalize()
    elif b is not None and n < b:
        reason = f"rating dropped from {b} to {n}"
    elif n < minscore:
        reason = f"rating {n} is below your profile's minimum {minscore}"
    elif upgrades and (after.get("cutoff_not_met") or (cutoff and n < cutoff)):
        reason = f"{item['app'].capitalize()} would keep looking for an upgrade (quality or score cutoff not reached)"
    ctx.log(key, f"Rating in {item['app'].capitalize()}: before {b}, after {n}")
    if reason:
        a.protect(item)
        ctx.log(key, f"Protected from automatic replacement ({reason}): item un-monitored and tagged 'audiograft'", "warning")


def reject(ctx, key):
    item = ctx.db.get_item(key)
    plan = json.loads(item["plan"]) if item and item["plan"] else None
    if plan:
        for d in plan["downloads"]:
            ctx.db.add_attempt(key, d["guid"], "", "rejected", "rejected by user")
        cleanup(ctx, [d["handle"] for d in plan["downloads"]])
    purge_cache(ctx, key)
    ctx.db.update_item(key, status="wanted", plan=None, note="Rejected - you can search again", progress=0)
    ctx.log(key, "Plan rejected; those versions will not be proposed again")


def housekeeping(ctx):
    cfg = ctx.cfg()
    for p in ctx.db.old_backups(cfg["after"]["backup_days"]):
        try:
            if os.path.exists(p):
                os.remove(p)
                ctx.log(None, f"Deleted old backup {os.path.basename(p)}")
        except OSError:
            continue
        ctx.db.del_backup(p)


def run_guarded(ctx, key, fn):
    """Run a step; turn exceptions into a readable status instead of crashing the worker."""
    try:
        fn(ctx, key)
    except UpToDate as e:
        ctx.db.update_item(key, status="up_to_date", note=str(e), step="", progress=0, checked=time.time(),
                           available=None)
        ctx.log(key, f"Nothing better found by the names ({e}); nothing was downloaded")
    except Skip as e:
        item = ctx.db.get_item(key) or {}
        keep_status = "wanted" if "verification failed" in str(e) else "no_source"
        ctx.db.update_item(key, status=keep_status, note=str(e), step="", progress=0, checked=time.time())
        ctx.db.add_history(key, "checked_detail", str(e)[:200])
        ctx.log(key, str(e), "warning")
        purge_cache(ctx, key)
    except Exception as e:  # noqa: BLE001
        ctx.db.update_item(key, status="failed", note=str(e)[:300], step="", progress=0)
        ctx.log(key, f"{type(e).__name__}: {e}", "error")
        ctx.log(key, traceback.format_exc()[-600:], "error")
        try:
            purge_cache(ctx, key)
        except Exception:  # noqa: BLE001
            pass
