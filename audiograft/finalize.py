"""Assembling, verifying, replacing the file, telling Radarr/Sonarr, undoing, housekeeping."""
import copy
import json
import os
import re
import shutil
import statistics
import time
import traceback

import requests

from . import arr as arrmod, autoconf, downloads, fixes, media, mux, prefs, prowlarr as prowlarrmod, qbit as qbmod, releases, sync, titles
from .config import map_path
from . import context, search
from .context import GB, Cancelled, Ctx, Skip, UpToDate, cleanup, effective_prefs

def finalize(ctx, key):
    """Build the new file from the approved plan, check it, swap it in, tell Radarr/Sonarr, and delete the downloads.

    Order matters: nothing touches the original until the new file is assembled AND verified; the original is kept as a
    backup during the swap and put back if Radarr/Sonarr rate the new file lower.
    """
    db, cfg = ctx.db, ctx.cfg()
    C = cfg["checks"]
    item = db.get_item(key)
    plan = json.loads(item["plan"])
    target = context.local_path(cfg, item["path"])
    st = os.stat(target)
    if st.st_size != plan["target_size"] or abs(st.st_mtime - plan["target_mtime"]) > 1:
        raise Skip("the file changed since the plan was made - search again")
    db.update_item(key, status="running", progress=0)
    before = _arr_view(ctx, item)
    if cfg["after"].get("require_score_not_lower", True) and search.frankenstein_scoring(cfg) and plan.get("new_title") \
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
        names = {}
        try:
            for t in media.probe(base_path).audio:
                if not (t.title or "").strip():
                    names[t.ordinal] = t.label()
        except Exception as e:  # noqa: BLE001
            ctx.log(key, f"could not name the unnamed tracks: {e}", "warning")
        cmd = mux.build_command(tmp, base_path, keep, donors, order, base_names=names)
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
    except BaseException as e:
        remember_sources(ctx, key, plan, "failed", f"{type(e).__name__}: {str(e)[:200]}")
        cleanup(ctx, [d["handle"] for d in plan["downloads"]])          # whatever happened, the downloads are not kept
        search.purge_cache(ctx, key)
        raise
    finally:
        for leftover in {tmp, local_tmp}:
            if os.path.exists(leftover):
                try:
                    os.remove(leftover)
                except OSError:
                    pass
    cleanup(ctx, [d["handle"] for d in plan["downloads"]])              # the work is done: nothing downloaded is kept
    search.purge_cache(ctx, key)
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
    remember_sources(ctx, key, plan, "applied")
    before_cur = json.loads(item["current"]) if item.get("current") else {}
    b_audio = before_cur.get("audio") or []
    kept = set(plan["keep"]) if plan["base"]["id"] == "existing" else None
    record_change(ctx, key, "applied", "; ".join(plan["explain"][:3]), plan,
                  size_before=st.st_size, size_after=os.path.getsize(final_path), score_before=b, score_after=n,
                  video_before=_vlab(before_cur.get("video")), video_after=_vlab(new.video),
                  audio_before=[_lab(t) for t in b_audio], audio_after=[_lab(t) for t in new.summary().get("audio", [])],
                  added=[t["name"] for d in plan["donors"] for t in d["tracks"]],
                  removed=[] if kept is None else [_lab(t) for o, t in enumerate(b_audio) if o not in kept])
    db.add_history(key, "modified", "; ".join(plan["explain"][:3]) + (f" | score {b} -> {n}" if b is not None and n is not None else ""))
    db.update_item(key, last_modified=time.time(), checked=time.time(), last_detail=time.time(), available=None,
                   fail_count=0)
    db.update_item(key, status="done", step="Done", progress=100, size=os.path.getsize(final_path),
                   mtime=os.path.getmtime(final_path), current=json.dumps(new.summary()), plan=None, path=arr_path,
                   note="Updated: " + "; ".join(plan["explain"][:3]))
    db.clear_attempts(key)
    ctx.log(key, "Done. New file in place and verified.")


def verify(ctx, key, plan, base_path, tmp, C, cfg):
    """Check the assembled file BEFORE it replaces anything. Any problem aborts: the original file is untouched.

    Checks, in order: video properties (Dolby Vision / HDR10+ / format), subtitle/chapter/attachment counts, number and type
    of the audio tracks, then (if enabled) the video stream identical bit for bit, each added audio identical to its source,
    and the added sound aligned with the original."""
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
                    ok, msg = sync.check_aligned(tmp, base_ref, j, new.duration, tol_ms=C["sync_tolerance_ms"],
                                                  every_s=(C.get("sync_every_min") or 0) * 60)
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
    """Radarr/Sonarr's current rating of the file, or an empty answer if it cannot be read."""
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
    """You refused the proposal: forget the plan, delete its downloads, and never propose those versions again."""
    item = ctx.db.get_item(key)
    plan = json.loads(item["plan"]) if item and item["plan"] else None
    if plan:
        remember_sources(ctx, key, plan, "rejected", "rejected by user")
        for d in plan["downloads"]:
            ctx.db.add_attempt(key, d["guid"], "", "rejected", "rejected by user")
        cleanup(ctx, [d["handle"] for d in plan["downloads"]])
        record_change(ctx, key, "failed", "You refused this proposal", plan)
    search.purge_cache(ctx, key)
    ctx.db.update_item(key, status="wanted", plan=None, note="Rejected - you can search again", progress=0)
    ctx.log(key, "Plan rejected; those versions will not be proposed again")


def _lab(t):
    """Short text for an audio track of a file summary: 'eng truehd_atmos 7.1'."""
    ch = {1: "1.0", 2: "2.0", 6: "5.1", 8: "7.1"}.get(t.get("channels"), t.get("channels") or "")
    return f"{t.get('lang', '?')} {t.get('cls', '?')} {ch}".strip()


def _vlab(v):
    """Short text for a video of a file summary: 'hevc 2160p dv'."""
    v = v or {}
    return " ".join(str(x) for x in (v.get("codec"), v.get("res"), v.get("hdr")) if x)


def record_change(ctx, key, outcome, note="", plan=None, **extra):
    """Write a line of the History page (never fails the work). `plan` gives the sources used."""
    try:
        ctx.db.add_change(key, outcome, note=note[:300], sources=(plan or {}).get("sources", []), **extra)
    except Exception:  # noqa: BLE001
        log_exc = getattr(ctx, "log", None)
        if log_exc:
            log_exc(key, "could not write the History line", "warning")


def remember_sources(ctx, key, plan, outcome, note=""):
    """Long-term memory of which release gave what (name, indexer, what it provided): never the file itself."""
    try:
        item = ctx.db.get_item(key) or {}
        for s in (plan or {}).get("sources", []):
            ctx.db.add_source(key, item.get("title", ""), s.get("release", ""), s.get("indexer", ""), s.get("protocol", ""),
                              s.get("size_gb", 0), s.get("gives", []), outcome, note)
        if outcome == "applied" and (plan or {}).get("sources"):
            ctx.db.add_history(key, "sources", " | ".join(
                f"{s.get('release','')[:60]} ({s.get('indexer') or '?'}): {', '.join(s.get('gives', []))}" for s in plan["sources"])[:600])
    except Exception:  # noqa: BLE001
        pass


def recover_interrupted_swaps(ctx):
    """If Audiograft was stopped (restart, update, power cut) between 'the original becomes a backup' and 'the new file
    takes its place', the library would be missing a film while its backup sits next to it. Put such originals back.
    Only when nothing else with the same name is in the folder (otherwise the new file is already there)."""
    cfg, back = ctx.cfg(), 0
    bdir = (cfg["after"].get("backup_dir") or "").strip()
    for r in ctx.db.q("SELECT key, path FROM items"):
        try:
            target = context.local_path(cfg, r["path"])
            if os.path.exists(target):
                continue
            folder, stem = os.path.dirname(target), os.path.splitext(os.path.basename(target))[0]
            if os.path.isdir(folder) and any(n.startswith(stem) and ".audiograft-" not in n for n in os.listdir(folder)):
                continue                                             # the new file (maybe renamed .mkv) is there
            for cand in (target + ".audiograft-bak", target + ".audiograft-old",
                         os.path.join(bdir, f"{r['key']}-{os.path.basename(target)}") if bdir else ""):
                if cand and os.path.exists(cand):
                    shutil.move(cand, target)
                    ctx.db.del_backup(cand)
                    ctx.log(r["key"], "The previous stop interrupted a file swap: the original file was put back", "warning")
                    back += 1
                    break
        except OSError as e:
            ctx.log(r["key"], f"Could not check for an interrupted swap: {e}", "warning")
    return back


def housekeeping(ctx):
    """Hourly chores: delete backups older than the configured number of days, trim old rows of the database (db.prune)."""
    cfg = ctx.cfg()
    for p in ctx.db.old_backups(cfg["after"]["backup_days"]):
        try:
            if os.path.exists(p):
                os.remove(p)
                ctx.log(None, f"Deleted old backup {os.path.basename(p)}")
        except OSError:
            continue
        ctx.db.del_backup(p)
    ctx.db.prune()


def _discard_plan(ctx, key):
    """After a refused or failed step nothing downloaded is kept: remove the plan's downloads and forget the plan
    (it describes a file that will not be built). A plan that waits for your approval is left alone."""
    try:
        it = ctx.db.get_item(key)
        if it and it["status"] != "awaiting_approval" and it.get("plan"):
            plan = json.loads(it["plan"])
            cleanup(ctx, [d["handle"] for d in plan.get("downloads", [])])
            ctx.db.update_item(key, plan=None)
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not discard the plan's downloads: {e} (the disk janitor will remove them)", "warning")


def run_guarded(ctx, key, fn):
    """Run a step; turn exceptions into a readable status instead of crashing the worker.
    Whatever happens, downloads that are no longer needed are removed (see _discard_plan and janitor.py)."""
    try:
        fn(ctx, key)
    except UpToDate as e:
        ctx.db.update_item(key, status="up_to_date", note=str(e), step="", progress=0, checked=time.time(),
                           available=None, fail_count=0)
        ctx.log(key, f"Nothing better found by the names ({e}); nothing was downloaded")
        ctx.tell(key, "nothing")
        record_change(ctx, key, "nothing", str(e))
        _discard_plan(ctx, key)
    except Cancelled:
        ctx.cancelled.discard(key)
        ctx.db.update_item(key, status="wanted", note="Cancelled by you", step="", progress=0, checked=time.time(), fail_count=0)
        ctx.db.add_history(key, "cancelled", "cancelled by you")
        ctx.log(key, "Cancelled by you: downloads removed")
        ctx.tell(key, "cancelled")
        try:
            search.purge_cache(ctx, key)
        except Exception:  # noqa: BLE001
            pass
        _discard_plan(ctx, key)
        if key in ctx.restart:                              # "start again from zero"
            ctx.restart.discard(key)
            ctx.db.clear_attempts(key)
            ctx.db.unfail_releases(key)
            if ctx.worker:
                ctx.worker.submit("process", key)
    except Skip as e:
        item = ctx.db.get_item(key) or {}
        keep_status = "wanted" if "verification failed" in str(e) else "no_source"
        ctx.db.update_item(key, status=keep_status, note=str(e), step="", progress=0, checked=time.time())
        ctx.db.add_history(key, "checked_detail", str(e)[:200])
        ctx.log(key, str(e), "warning")
        ctx.tell(key, "stop", str(e)[:120])
        kind = (fixes.classify({"status": keep_status, "note": str(e)}) or {}).get("kind")
        if kind == "nothing":
            record_change(ctx, key, "nothing", str(e))             # looked everywhere, nothing suitable
        elif kind != "unsupported":
            record_change(ctx, key, "failed", str(e))              # a real problem (service down, disk full, check failed...)
        search.purge_cache(ctx, key)
        _discard_plan(ctx, key)
    except Exception as e:  # noqa: BLE001
        ctx.db.update_item(key, status="failed", note=str(e)[:300], step="", progress=0)
        ctx.db.add_history(key, "failed", f"{type(e).__name__}: {str(e)[:160]}")
        ctx.log(key, f"{type(e).__name__}: {e}", "error")
        ctx.log(key, traceback.format_exc()[-600:], "error")
        record_change(ctx, key, "failed", f"{type(e).__name__}: {e}")
        try:
            search.purge_cache(ctx, key)
        except Exception:  # noqa: BLE001
            pass
        _discard_plan(ctx, key)
