"""Looking for better versions: Prowlarr search, release checks, candidate list, what is available."""
import copy
import json
import os
import re
import shutil
import statistics
import threading
import time
import traceback

import requests

from . import arr as arrmod, autoconf, downloads, media, mux, prefs, prowlarr as prowlarrmod, qbit as qbmod, releases, sync, titles
from .config import map_path
from . import context, janitor
from .context import GB, Ctx, Skip, UpToDate, effective_prefs

def _estimate_kbps(size, duration, tracks):
    """Video bitrate estimated from the file size, the duration and the audio tracks (what is left after the audio)."""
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
            downloads.delete(cfg, [h], "version only measured, no longer needed")


def scan_release_full(ctx, key, item, rel_row, r):
    """Download one version completely and measure it exactly (real bytes per stream). The file is kept while this
    item is being worked on (so assembling needs no second download) and the result is stored in the release
    database, so each version is measured only once."""
    cfg = ctx.cfg()
    raw = json.loads(rel_row["raw"])
    raw["protocol"] = rel_row["protocol"]
    keep = cfg["download"]["keep_versions"]
    downloads.ensure_space(cfg, raw, evict=lambda: purge_cache(ctx, key), sweep=lambda: janitor.sweep(ctx, aggressive=True),
                           say=lambda t: ctx.step(key, t), timeout=600)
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
            downloads.delete(cfg, [handle], "version measured and not kept" if ok else "measuring this version failed")


def cache_gb(ctx, key):
    """GB of fully downloaded versions currently kept for one file."""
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
        downloads.delete(ctx.cfg(), handles, "kept versions cleared (cache purge)")


def source_from_media(sid, kind, title, mi):
    """A candidate source (video + tracks) built from a measured file."""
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
    """True when searches go through Prowlarr (settings: source auto/prowlarr, and Prowlarr is set up)."""
    src = cfg["search"].get("source", "auto")
    have = cfg["prowlarr"]["enabled"] and cfg["prowlarr"]["url"] and cfg["prowlarr"]["api_key"]
    return bool(have and src in ("auto", "prowlarr"))


def frankenstein_scoring(cfg):
    """Predicting the Radarr/Sonarr score of the combined file needs the new file to carry a descriptive name."""
    P = cfg["preferences"]
    return bool(P.get("optimize_arr_score", True) and P.get("arr_score_weight") and cfg["after"].get("rename_to_match", True))


def search_query(item):
    """The text sent to the indexers: the title without parentheses."""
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


SEASON_TTL = 2 * 3600


def season_query(item):
    """'Show S02' for an episode 'Show S02E05': one search for the whole season instead of one per episode."""
    t = re.sub(r"\s+S\d+E\d+\s*$", "", item["title"]).strip()
    return f"{search_query({'title': t})} S{int(item['season']):02d}"


def _search_found(ctx, key, item, q, tv):
    """Ask Prowlarr (every indexer at once) for a title and return the raw results."""
    t0 = time.time()
    ctx.log(key, f"Asking Prowlarr (all indexers) for: {q}")
    found = prowlarr_search_all(ctx, key, q, tv)
    ctx.stage(key, "prowlarr", None, "done", f"{len(found)} results in {time.time() - t0:.1f} s")
    ctx.log(key, f"Prowlarr returned {len(found)} results in {time.time() - t0:.1f} s")
    cap = ctx.cfg()["search"].get("prowlarr_max_results", 1000)
    if cap and len(found) > cap:
        ctx.log(key, f"Only the first {cap} of {len(found)} results are read (setting 'Results read per search')")
        found = found[:cap]
    return found


def prowlarr_releases(ctx, key, item, a, whole_season=None):
    """Search through Prowlarr, then ask Radarr/Sonarr to read every result: keep only those that are THIS movie or
    episode, and take their custom-format score and languages from Radarr/Sonarr. Every step is timed and shown.
    TV: ONE search covers the whole season (kept for 2 hours): the other episodes of the season reuse it, and an episode
    that finds nothing in it gets its own search."""
    cfg = ctx.cfg()
    if whole_season is None:
        whole_season = item["app"] == "sonarr" and item.get("season") is not None and cfg["search"].get("season_search", True)
    out = _match_results(ctx, key, item, a, _season_results(ctx, key, item) if whole_season else None)
    if whole_season and not out:
        ctx.log(key, "Nothing for this episode in the season search: searching this episode alone")
        out = _match_results(ctx, key, item, a, None)
    return out


def _season_results(ctx, key, item):
    """For TV: one search per season, shared by all its episodes (two episodes never search at the same time)."""
    sk = (item.get("series_id"), item.get("season"))
    with ctx.season_locks.setdefault(sk, threading.Lock()):      # two episodes of one season never search at once
        hit = ctx.season_cache.get(sk)
        if hit and time.time() - hit[0] < SEASON_TTL:
            ctx.log(key, f"Season search already done {int((time.time() - hit[0]) / 60)} min ago: reusing its {len(hit[1])} results")
            ctx.stage(key, "prowlarr", "1. Prowlarr: season search already done", "done", f"{len(hit[1])} results reused")
            return hit[1]
        found = _search_found(ctx, key, item, season_query(item), True)
        ctx.season_cache[sk] = (time.time(), found)
        return found


def _match_results(ctx, key, item, a, found):
    """Ask Radarr/Sonarr to read every result (title, language, score) in parallel and keep those that are this movie/episode."""
    from concurrent.futures import ThreadPoolExecutor, as_completed
    cfg = ctx.cfg()
    name = item["app"].capitalize()
    if found is None:
        found = _search_found(ctx, key, item, search_query(item), item["app"] == "sonarr")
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
        r = dict(r)                                  # a season's results are shared by its episodes: never modify the shared copy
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


def best_name(ctx, item, base_title, tracks):
    """The file name that Radarr/Sonarr rate highest: it names the 1, 2 or 3 best kinds of audio kept in the file
    (naming a track that costs points is optional, naming one that earns points is not)."""
    tr = [{"cls": t.cls, "channels": t.channels, "bitrate": t.bitrate} for t in tracks]
    best = None
    for kinds in (3, 2, 1):
        title = titles.compose_title(base_title, tr, kinds)
        info = ctx.parse(item["app"], title)
        sc = info["score"] if info and info.get("score") is not None else None
        if best is None or (sc is not None and (best[0] is None or sc > best[0])):
            best = (sc, title)
    return best


def make_scorer(ctx, item):
    """scorer(source, tracks) -> (predicted Radarr/Sonarr score | None, release-style name of the combined file)."""
    def scorer(src, tracks):
        """Radarr/Sonarr score a file with this content would get."""
        return best_name(ctx, item, src["title"], tracks)
    return scorer


MUX_EXT = (".mkv", ".mp4", ".m4v", ".mov", ".avi", ".ts", ".m2ts")     # containers mkvmerge reads; the result is always .mkv


def with_heartbeat(ctx, key, label, fn, expect=120):
    """Run fn() (one long blocking call) while the item's step shows the elapsed time and a moving bar."""
    import threading
    stop, t0 = threading.Event(), time.time()

    def beat():
        """Heartbeat: updates the progress shown while a long call is waiting."""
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
        """Order the versions: the most promising first (by your preferences, then by Radarr/Sonarr score)."""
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
                if isinstance(e, downloads.NoSpace):
                    ctx.log(key, "The download drive is full: the remaining versions are judged by their names", "warning")
                    break
            done += 1
    out = []
    for r, row, view in keep:                          # EVERY version found is judged: no cut-off
        c = view.get("cache")
        if c and not os.path.exists(c["path"]):          # someone deleted it: it is only measured, not on disk
            view.pop("cache")
            c = None
        out.append({"id": r["guid"], "kind": "release", "title": r["title"], "video": view["video"],
                    "cache": c, "cached": bool(c),
                    "tracks": releases.view_to_tracks(view), "size_gb": (r.get("size") or 0) / GB, "raw": r,
                    "penalty": 0.0 if r.get("protocol") == pref else 0.3})
    return out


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
