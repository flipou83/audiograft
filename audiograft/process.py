"""Working on one file: choose candidates, download, align audio, plan."""
import copy
import json
import os
import re
import shutil
import statistics
import time
import traceback

import requests

from . import janitor, arr as arrmod, autoconf, downloads, media, mux, prefs, prowlarr as prowlarrmod, qbit as qbmod, releases, sync, titles
from .config import map_path
from . import context, search
from . import finalize as fin
from .context import GB, Cancelled, Ctx, Skip, UpToDate, cleanup, effective_prefs
from .search import *  # noqa: F401,F403

def record_decision(ctx, key, trace):
    """Keep the reasoning (shown under the result on the card) and write it to the file's log."""
    ctx.db.update_item(key, decision=json.dumps(trace))
    for line in trace:
        ctx.log(key, "decision: " + line)


def process_item(ctx, key):
    """The search for one file (the heart of Audiograft).

    1. Read the release NAMES only (like Radarr/Sonarr). If nothing could be better, stop: nothing is downloaded.
    2. Otherwise, repeatedly: ask the planner for the best combination of video + audio among ALL versions seen; download the
       versions it needs and does not have yet (measuring them for real); re-plan with the real content.
    3. When the plan only needs files already downloaded, align the sound (sync check), store the plan, and either wait for
       your approval or build it at once (automatic mode).
    Any exit (done, nothing better, error) removes what was downloaded.
    """
    db, cfg = ctx.db, ctx.cfg()
    item = db.get_item(key)
    if not item:
        return
    ctx.rel_cache.pop(key, None)
    ctx.stages[key] = []
    ctx.story[key] = []
    ctx.tell(key, "start")
    P = effective_prefs(ctx, item)
    db.update_item(key, status="running", note="", progress=0)
    path = context.local_path(cfg, item["path"])
    if not os.path.exists(path):
        from .scan import heal_missing
        if heal_missing(ctx, item) == "removed":
            return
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
    told, last_sig, n_try = set(), None, 0          # for the story shown on the file
    try:
        for loop in range(500):                       # each turn measures or rejects one version; ends when nothing is left
            if loop == 0 and cfg["search"].get("precheck_names", True):
                # step 1: only the release NAMES, like Radarr/Sonarr do. Nothing is downloaded or opened.
                cands = search.candidates_for(ctx, key, item, cur, orig, failed, real, names_only=True)
                ctx.step(key, "Working out the best combination", 0)
                trace = []
                p0, why0 = prefs.plan(P, orig, cur_src, cands, scorer=scorer, arr_weight=weight if scorer else 0,
                                      size_caps=remux_caps(ctx, key, cur_src, P), min_score=minscore,
                                      no_lower=cfg["after"].get("require_score_not_lower", True), trace=trace)
                record_decision(ctx, key, trace)
                n_rel = len(ctx.rel_cache.get(key) or [])
                db.update_item(key, last_names=time.time())
                if not p0:
                    db.add_history(key, "checked_names", f"{n_rel} versions seen, nothing better: {why0}")
                    raise UpToDate(why0)
                av = available_summary(cur_src, p0, cands, n_rel)
                db.update_item(key, available=json.dumps(av))
                db.add_history(key, "upgrade_possible", f"{av['text']} (from names; {n_rel} versions seen)")
                ctx.log(key, "By the names, an upgrade looks possible (" + av["text"] + "): looking at the versions in detail")
                ctx.tell(key, "goal", av["text"])
                if cfg["search"].get("probe_mode", "none") != "none":
                    cands = search.candidates_for(ctx, key, item, cur, orig, failed, real)
            elif loop == 0:
                cands = search.candidates_for(ctx, key, item, cur, orig, failed, real)
            failed = db.tried_guids(key)
            cands = [c for c in cands if c["id"] not in failed]
            for g, rl in real.items():                         # downloaded versions are known for real now
                cands = [c for c in cands if c["id"] != g] + [rl["src"]]
            # the same release offered by another indexer is the same files: never download it a second time
            have = {prefs.dupe_name(c) for c in cands if c["id"] in real}
            cands = [c for c in cands if c["id"] in real or prefs.dupe_name(c) not in have]
            caps = remux_caps(ctx, key, cur_src, P)
            if caps and loop == 0:
                ctx.log(key, "Size cap: " + "; ".join(
                    f"{res} {c['cap']:.1f} GB ({P['video']['remux_cap']['percent']}% of {c['ref']:.1f} GB, "
                    f"{P['video']['remux_cap'].get('reference', 'largest')} of {c['n']} remux)" for res, c in caps.items()))
            ctx.step(key, "Working out the best combination", 0)
            trace = []
            plan, why = prefs.plan(P, orig, cur_src, cands, scorer=scorer, arr_weight=weight if scorer else 0,
                                   size_caps=caps,
                                   min_score=minscore, no_lower=cfg["after"].get("require_score_not_lower", True), trace=trace)
            record_decision(ctx, key, trace)
            if not plan:
                raise Skip(why)
            ctx.log(key, f"Best combination: video from {_name(plan['video_source'], cands)}, "
                         f"score {plan['score_new']} (now {plan['score_cur']}), about {plan.get('est_size_gb')} GB"
                         + (f" (cap {plan['size_cap_gb']} GB)" if plan.get("size_cap_gb") else ""))
            if plan.get("arr_score") is not None:
                ctx.log(key, f"  predicted {item['app'].capitalize()} score of the combined file: {plan['arr_score']}"
                             f" (current file: {plan.get('arr_score_cur')})")
            used = {plan["video_source"], *[d["source"] for d in plan["donors"]]}
            for g in [g for g in real if g not in used and g not in told]:       # opened, but the new plan does not need it
                told.add(g)
                ctx.tell(key, "unused", next((c["title"] for c in cands if c["id"] == g), g)[:70])
            sig = (plan["video_source"], tuple(sorted(d["source"] for d in plan["donors"])))
            if sig != last_sig:
                last_sig = sig
                ctx.tell(key, "plan", _name(plan["video_source"], cands),
                         ", ".join(_name(d["source"], cands) for d in plan["donors"]) or "-")
            need = [s for s in {plan["video_source"], *[d["source"] for d in plan["donors"]]}
                    if s != "existing" and s not in real]
            publish_dl(ctx, key, plan, cands, real, running=need[0] if need else None)
            if need:
                g = need[0]
                c = next(c for c in cands if c["id"] == g)
                n_try += 1
                ctx.tell(key, "try", n_try, c["title"][:70], round(c.get("size_gb") or 0, 1), _gives_text(plan, cands, g))
                try:
                    real[g] = download_source(ctx, key, item, c, cur, on_pct=lambda *a, g=g: _dl_pct(ctx, key, g, *a))
                    ctx.tell(key, "got", ", ".join(t.label() for t in real[g]["mi"].audio) or "-")
                except Skip as e:
                    if getattr(e, "space", False):
                        raise                       # not this version's fault: the disk is full, try again later
                    ctx.log(key, f"Skipping '{c['title'][:60]}': {e}", "warning")
                    ctx.tell(key, "fail", str(e)[:100])
                    db.add_attempt(key, g, c["title"], "failed", str(e))
                    db.add_history(key, "download_failed", f"{c['title'][:80]}: {e} (this version is ignored from now on)")
                    db.mark_release(key, g, "failed")
                    failed.add(g)
                    dl_failures += 1
                    if dl_failures >= 15:        # a safety stop: something is wrong with the download client or the indexers
                        raise Skip(f"{dl_failures} downloads failed in a row: check SABnzbd / qBittorrent / your indexers")
                continue
            result = align_and_plan(ctx, key, item, plan, cur, cur_src, cands, real, orig, path)
            if result == "retry":
                continue
            db.update_item(key, plan=json.dumps(result), progress=100, last_detail=time.time(), fail_count=0,
                           available=json.dumps(available_summary(cur_src, plan, cands, len(ctx.rel_cache.get(key) or []))))
            db.add_history(key, "checked_detail", "a plan was prepared")
            ctx.tell(key, "ready")
            if not cfg["after"].get("keep_unused_versions"):
                purge_cache(ctx, key, keep_guids={d["guid"] for d in result["downloads"]})
            if cfg["mode"] == "auto":
                ctx.log(key, "Automatic mode: applying now")
                fin.finalize(ctx, key)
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
        ctx.dlplan.pop(key, None)             # the download overview is only shown while the search runs


def dl_overview(plan, cands, real, running=None):
    """What the current plan needs to download, for the page ("version 2 of 3"): one entry per release to look inside
    (your current file is never listed), in the order they are downloaded, with what each one brings and its state:
    done (measured), run (downloading now) or wait."""
    ids = []
    for g in [plan["video_source"]] + [d["source"] for d in plan["donors"]]:
        if g != "existing" and g not in ids:
            ids.append(g)
    out = []
    for g in ids:
        c = next((x for x in cands if x["id"] == g), None)
        if not c:
            continue
        gives = []
        if g == plan["video_source"]:
            gives.append({"video": dict(c.get("video") or {})})
        for d in plan["donors"]:
            if d["source"] == g:
                tr = c.get("tracks") or []
                for o in d["tracks"]:
                    if 0 <= o < len(tr):
                        t = tr[o]
                        gives.append({"audio": {"lang": t.lang, "cls": t.cls, "ch": t.channels}})
        out.append({"guid": g, "title": (c.get("title") or "")[:90], "gb": round(c.get("size_gb") or 0, 1),
                    "proto": (c.get("raw") or {}).get("protocol") or "", "gives": gives,
                    "state": "done" if g in real else "run" if g == running else "wait", "pct": 100 if g in real else 0})
    return out


class Pace:
    """Download speed and time left, measured by Audiograft itself from the percentages it sees (the same way for SABnzbd and
    qBittorrent). Only the last minute counts, so the estimate follows the real speed. Unpacking has no estimate."""
    WINDOW = 90.0

    def __init__(self):
        self.pts = []                                   # (time, percent)

    def add(self, pct, now=None):
        """Record one reading."""
        now = now or time.time()
        self.pts.append((now, pct))
        self.pts = [p for p in self.pts if now - p[0] <= self.WINDOW]

    def _rate(self):
        """Percent per second over the window, or None while it is too early / nothing moves."""
        if len(self.pts) < 2:
            return None
        (t0, p0), (t1, p1) = self.pts[0], self.pts[-1]
        if t1 - t0 < 5 or p1 <= p0:
            return None
        return (p1 - p0) / (t1 - t0)

    def eta(self, pct):
        """Seconds left, or None."""
        r = self._rate()
        return None if not r else max(0, int((100 - pct) / r))

    def speed(self, size_gb):
        """MB per second, or None."""
        r = self._rate()
        return None if not r else round(size_gb * 1024 * r / 100, 1)


def _dl_pct(ctx, key, guid, pct, step=None, phase="download", eta=None, speed=None):
    """Progress of the download of one release, for the overview: percent, name of the step, time left, speed."""
    ov = ctx.dlplan.get(key)
    for i in (ov or {}).get("items", []):
        if i["guid"] == guid:
            i["pct"] = round(pct, 1)
            if step is not None:
                if i.get("phase") != phase:
                    i["since"] = time.time()                 # when this step began (shown while unpacking: no ETA there)
                i.update(step=step, phase=phase, eta=eta, speed=speed)


def publish_dl(ctx, key, plan, cands, real, running=None):
    """Make the download overview visible on the page (kept in memory only: it is rebuilt at every turn of the search)."""
    items = dl_overview(plan, cands, real, running)
    ctx.dlplan[key] = {"items": items, "total": len(items), "done": sum(1 for i in items if i["state"] == "done"),
                       "gb": round(sum(i["gb"] for i in items), 1)}


def _gives_text(plan, cands, g):
    """What a release is wanted for, in a few words ('the video, English TrueHD Atmos 7.1')."""
    parts = []
    if g == plan["video_source"]:
        parts.append("the video")
    c = next((x for x in cands if x["id"] == g), None)
    tr = (c or {}).get("tracks") or []
    for d in plan["donors"]:
        if d["source"] == g:
            parts += [tr[o].label() for o in d["tracks"] if 0 <= o < len(tr)]
    return ", ".join(parts) or "its content"


def remember(ctx, key, cand, mi):
    """Write down what a downloaded version REALLY contains, so that the next round (after a restart, a retry...) knows
    it without downloading it again just to look inside."""
    try:
        row = next((r for r in ctx.db.list_releases(key) if r["guid"] == cand["id"]), None)
        if row:
            view = json.loads(row["info"]) if row.get("info") else {"video": {}, "audio": []}
            view.setdefault("video", {})
            ctx.db.set_release_info(key, cand["id"], releases.apply_probe(view, mi, full=True), probed=2)
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not write down what '{cand['title'][:40]}' contains: {e}", "warning")


def _name(sid, cands):
    """Readable name of a source in the plan ('your current file' or the release title)."""
    if sid == "existing":
        return "your current file"
    return next((c["title"][:60] for c in cands if c["id"] == sid), sid)


def download_source(ctx, key, item, cand, cur, on_pct=None):
    """Download one release completely (or reuse the copy kept while this file is worked on, or the download that was
    already under way before a restart) and measure its real content."""
    cfg = ctx.cfg()
    c = cand.get("cache")
    if c and os.path.exists(c["path"]):
        ctx.log(key, f"Using the copy already downloaded: '{cand['title'][:70]}'")
        mi = media.probe(c["path"], exact=True)
        src = source_from_media(cand["id"], "release", cand["title"], mi)
        src["penalty"], src["cached"] = cand.get("penalty", 0), True
        return {"path": c["path"], "handle": c["handle"], "mi": mi, "src": src}
    proto = cand["raw"].get("protocol")

    pace = Pace()

    def progress(pct, txt):
        """Called by the download wait loop: updates the step shown and the overview (percent, step, time left, speed)."""
        phase = downloads.phase_of(txt)
        eta = speed = None
        if phase == "download":
            pace.add(pct)
            eta, speed = pace.eta(pct), pace.speed(cand["size_gb"])
        ctx.step(key, f"{txt} ({cand['title'][:40]})", pct)
        if on_pct:
            on_pct(pct, txt, phase, eta, speed)

    stall, longest = cfg["download"]["stall_minutes"] * 60, cfg["download"]["max_hours"] * 3600
    p = handle = None
    # 1) after a restart the download may already be under way (or finished): pick it up instead of starting again
    old = downloads.reattach(cfg, item, cand["id"])
    if old:
        ctx.log(key, f"Picking up the download that was already under way: '{cand['title'][:70]}'")
        try:
            p = downloads.wait_done(cfg, old, item, progress, stall, longest)
            handle = old
        except Cancelled:
            downloads.delete(cfg, [old], "you cancelled / restarted this file")
            raise
        except downloads.TooSlow as e:                 # not worth waiting for: drop it, the planner uses other versions
            downloads.delete(cfg, [old], f"too slow: {e}")
            raise Skip(str(e))
        except Exception as e:  # noqa: BLE001
            ctx.log(key, f"The earlier download could not be used ({e}): starting it again", "warning")
            downloads.delete(cfg, [old], f"earlier download unusable: {e}")
    # 2) otherwise start a new one (after making sure the drive has room for it)
    if p is None:
        ctx.log(key, f"Downloading '{cand['title'][:70]}' ({cand['size_gb']:.1f} GB, {proto})")
        tag = f"audiograft-{key}-{int(time.time())}"
        try:
            downloads.ensure_space(cfg, cand["raw"], evict=lambda: purge_cache(ctx, key),
                                   sweep=lambda: janitor.sweep(ctx, aggressive=True), say=lambda t: ctx.step(key, t))
        except downloads.NoSpace as e:
            sk = Skip(str(e))
            sk.space = True
            raise sk
        try:
            handle = downloads.start(cfg, cand["raw"], item, cand["title"], tag, guid=cand["id"])
        except Exception as e:  # noqa: BLE001
            raise Skip(f"could not start the download: {e}")
        try:
            p = downloads.wait_done(cfg, handle, item, progress, stall, longest)
        except Cancelled:
            downloads.delete(cfg, [handle], "you cancelled / restarted this file")
            raise
        except Exception as e:  # noqa: BLE001
            downloads.delete(cfg, [handle], f"download failed: {e}")
            raise Skip(str(e))
    ctx.step(key, "Analysing the download")
    mi = media.probe(p, exact=True)
    # the downloaded file is the truth: Atmos/DTS:X flags, real tracks, real bitrate
    src = source_from_media(cand["id"], "release", cand["title"], mi)
    src["penalty"] = cand.get("penalty", 0)
    ctx.log(key, "  really contains: " + ", ".join(t.label() for t in mi.audio))
    remember(ctx, key, cand, mi)
    return {"path": p, "handle": handle, "mi": mi, "src": src}


def pick_ref(base_tracks, donor_tracks, orig):
    """Choose the pair of audio tracks (one of the current file, one of the donor) that carry the same sound, to compare them."""
    langs_order = [orig] + [t.lang for t in base_tracks]
    for lg in langs_order:
        b = [t for t in base_tracks if t.lang == lg or (t.lang == "und" and lg == orig)]
        d = [t for t in donor_tracks if t.lang == lg or (t.lang == "und" and lg == orig)]
        if b and d:
            return b[0], d[0]
    return (base_tracks[0], donor_tracks[0]) if base_tracks and donor_tracks else (None, None)


def align_and_plan(ctx, key, item, plan, cur, cur_src, cands, real, orig, cur_path):
    """Check that every donor's sound lines up with the base file (delay, speed) and turn the chosen combination into the stored plan."""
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
                           every_s=(C.get("sync_every_min") or 0) * 60,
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
    sources = []
    for g, r in real.items():
        c = next((x for x in cands if x["id"] == g), None)
        if not c:
            continue
        gives = []
        if base_id == g:
            v = c.get("video") or {}
            gives.append("video " + " ".join(str(x) for x in (v.get("codec"), v.get("res"), v.get("hdr")) if x))
        for dd in donors_out:
            if dd["id"] == g:
                gives += [f"audio {t['lang']} {t['cls']}" for t in dd["tracks"]]
        if gives:
            raw = c.get("raw") or {}
            sources.append({"guid": g, "release": c["title"], "indexer": raw.get("indexer") or raw.get("indexerName") or "",
                            "protocol": raw.get("protocol") or "", "size_gb": round(c.get("size_gb") or 0, 1), "gives": gives})
    return {"base": {"id": base_id, "path": src_path(base_id)}, "keep": keep, "donors": donors_out, "sources": sources,
            "downloads": [{"guid": g, "handle": r["handle"]} for g, r in real.items()],
            "target_size": st.st_size, "target_mtime": st.st_mtime, "explain": exp,
            "score_new": plan["score_new"], "score_cur": plan["score_cur"],
            "order": plan.get("order"), "arr_score": plan.get("arr_score"), "arr_score_cur": plan.get("arr_score_cur"),
            "new_title": _new_title(ctx, item, plan)}


def _new_title(ctx, item, plan):
    """The name the new file will get (so Radarr/Sonarr can rate it correctly)."""
    try:
        return search.best_name(ctx, item, plan["base_title"], plan["final_audio"])[1]
    except Exception:  # noqa: BLE001
        return titles.compose_title(plan["base_title"], plan["final_audio"])


def explain(plan, base_id, base_mi, donors, cands, keep, cur_src):
    """The human-readable lines of a plan (what is kept, what is added, from which release)."""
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
    """Remember that a release was unusable for this file, with the reason."""
    if sid == "existing":
        return
    ctx.db.add_attempt(key, sid, _name(sid, cands), "failed", reason)




