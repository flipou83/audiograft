"""Reading the Radarr / Sonarr libraries (both at the same time) and registering each file."""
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
from . import context, search
from .context import GB, Ctx, Skip, UpToDate, effective_prefs

def scan(ctx):
    """The inventory: read every file of Radarr and Sonarr (in parallel), open each to read its tracks, and register it."""
    try:
        _scan(ctx)
    finally:
        if ctx.scan_info.get("running"):
            ctx.scan_info.update(running=False, finished=time.time(), phase="done", title="")


def _scan(ctx):
    """Radarr and Sonarr are read at the same time (two threads): they are independent programs."""
    import threading
    cfg = ctx.cfg()
    info = ctx.scan_info = {"running": True, "started": time.time(), "finished": None, "app": "", "phase": "",
                            "done": 0, "total": None, "title": "", "errors": [], "counts": {}, "apps": {}}
    enabled = [k for k in ("radarr", "sonarr") if cfg[k]["enabled"]]
    if not enabled:
        info["errors"].append("Neither Radarr nor Sonarr is enabled: turn one on in Settings")
    total_n = [0]
    lock = threading.Lock()

    def one(kind):
        """Scan one application (Radarr or Sonarr)."""
        ctx.log(None, f"Scanning {kind}...")
        meta, seen = {}, set()
        a = info["apps"][kind] = {"running": True, "phase": "asking", "done": 0, "total": None, "title": "", "note": "",
                                  "meta": meta, "started": time.time()}
        info["app"] = kind
        try:
            for it in ctx.arr(kind).items(meta):
                a.update(phase="analysing", total=meta.get("total"), title=it["title"], note="")
                seen.add(it["key"])
                try:
                    k = _register(ctx, cfg, it)
                    with lock:
                        total_n[0] += k
                except Exception as e:  # noqa: BLE001
                    ctx.log(it["key"], f"analysis failed: {e}", "error")
                a["done"] += 1
        except Exception as e:  # noqa: BLE001
            ctx.log(None, str(e), "error")
            info["errors"].append(str(e))
            a.update(running=False, phase="error")
            return
        a.update(running=False, phase="done", title="")
        gone = [m for m in MISSING if m.get("app") == kind]
        for m in gone[:40]:                                    # at most 40 per scan, one rescan each
            MISSING.remove(m)
            if heal_missing(ctx, m) == "removed":
                seen.discard(m["key"])
        info["counts"][kind] = len(seen)
        if seen:
            for old in ctx.db.list_items():
                if old["app"] == kind and old["key"] not in seen and old["status"] not in ("queued", "running", "awaiting_approval"):
                    ctx.db.delete_item(old["key"])
        else:
            info["errors"].append(f"{kind.capitalize()} answered but has no files on disk")

    threads = [threading.Thread(target=one, args=(k,), daemon=True, name=f"scan-{k}") for k in enabled]
    for t in threads:
        t.start()
    while any(t.is_alive() for t in threads):          # keep the old summary fields up to date (total of both apps)
        aps = list(info["apps"].values())
        info["done"] = sum(x["done"] for x in aps)
        info["total"] = sum(x["total"] or 0 for x in aps) or None
        time.sleep(0.5)
    for t in threads:
        t.join()
    aps = list(info["apps"].values())
    info["done"] = sum(x["done"] for x in aps)
    info.update(running=False, finished=time.time(), phase="done", title="")
    ctx.log(None, f"Scan finished ({total_n[0]} files analysed)")


MISSING = []          # filled during a scan: titles whose file is not on the disk (handled at the end of that app's reading)


def heal_missing(ctx, item):
    """The file Radarr/Sonarr point to is not on the disk. Ask them to look again (a rescan of that title). If they no
    longer have a file after it, the title is dropped from this list (it now shows as Missing in Radarr/Sonarr, which
    decides what to do about it). If they still see it, the problem is a folder Audiograft cannot open.
    Returns 'removed', 'still' or None (could not ask)."""
    a = ctx.arr(item["app"])
    key = item["key"]
    try:
        ctx.log(key, f"The file is not on the disk: asking {item['app'].capitalize()} to rescan this title")
        a.wait_command(a.rescan(item), 120)
        if a.has_file(item):
            ctx.db.update_item(key, note=f"{item['app'].capitalize()} still lists this file after a rescan, but Audiograft cannot open it: "
                                         f"check that its folder is shared with Audiograft (same path)")
            ctx.log(key, f"{item['app'].capitalize()} still lists the file: the folder is probably not shared with Audiograft", "warning")
            return "still"
        ctx.db.delete_item(key)
        ctx.log(None, f"{item['title']}: the file is gone from the disk and {item['app'].capitalize()} no longer lists it after a rescan. "
                      f"It is out of Audiograft's list; it now shows as Missing in {item['app'].capitalize()}.")
        return "removed"
    except Exception as e:  # noqa: BLE001
        ctx.log(key, f"Could not ask {item['app'].capitalize()} to rescan: {e}", "warning")
        return None


def _register(ctx, cfg, it):
    """Add or refresh one file in the database; detect files changed or replaced outside Audiograft."""
    key = it["key"]
    lp = context.local_path(cfg, it["path"])
    old = ctx.db.get_item(key)
    fields = {k: v for k, v in it.items() if k != "key"}
    fields["path"] = it["path"]
    try:
        st = os.stat(lp)
    except OSError:
        ctx.db.upsert_item(key, **fields, status="failed", note="file not found - check path mapping")
        MISSING.append({**it})
        return 0
    ext = os.path.splitext(lp)[1].lower()
    if ext not in search.MUX_EXT:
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


