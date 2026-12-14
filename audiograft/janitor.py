"""The janitor: keeps the download drive from filling up, by itself.

Everything Audiograft downloads is written down (table `downloads`). The janitor looks at what is really in
SABnzbd / qBittorrent (only Audiograft's own category: never what Radarr/Sonarr downloaded) and on disk, and removes
whatever is no longer needed:
  - a download is NEEDED while its file is being worked on, or while a prepared replacement waits for your approval;
  - everything else is removed: files that stayed after a restart, after an error, after a refused plan, versions
    that were only measured, jobs the client forgot but whose folder is still on the disk.
It runs at start-up, then every few minutes, and at once when the disk is nearly full.
"""
import json
import logging
import os
import shutil
import threading
import time

from . import downloads
from .context import local_path

log = logging.getLogger("audiograft.janitor")
_lock = threading.Lock()
RECENT = 6 * 3600          # a download Audiograft started less than 6 hours ago is never cleaned up, whatever the mode
MIN_AGE = 15 * 60          # a finished job is left alone for 15 minutes (something may still be reading it)
# A category that Radarr/Sonarr (or anyone else) may use too: the janitor never cleans these, it would delete
# downloads that are not Audiograft's. Audiograft's own category is "audiograft".
SHARED_CATEGORIES = {"", "*", "default", "movies", "movie", "tv", "tv-sonarr", "radarr", "sonarr", "radarr-movies", "series"}


def _own_category(name):
    """The category name if it is Audiograft's own; '' for shared names (movies, tv...) that the janitor must never clean."""
    c = (name or "").strip()
    return c if c.lower() not in SHARED_CATEGORIES else ""


def _needed(db):
    """Which downloads are still needed (a prepared replacement waits for approval) and which files are being worked on."""
    need, busy = set(), set()
    for r in db.q("SELECT key,status,plan FROM items WHERE status IN ('running','queued','awaiting_approval')"):
        if r["status"] != "awaiting_approval":
            busy.add(r["key"])
        elif r["plan"]:
            try:
                for d in json.loads(r["plan"]).get("downloads", []):
                    need.add((d["handle"]["client"], str(d["handle"]["id"])))
            except (ValueError, KeyError, TypeError):
                pass
    return need, busy


def _library_paths(ctx, cfg):
    """Paths of every library file, so a cleanup can never touch one."""
    out = []
    for r in ctx.db.q("SELECT path FROM items"):
        try:
            out.append(os.path.abspath(local_path(cfg, r["path"])))
        except Exception:  # noqa: BLE001
            pass
    return out


def _safe_root(root, lib):
    """Never remove anything that is, or contains, a file of your library."""
    root = os.path.abspath(root)
    if len([p for p in root.split(os.sep) if p]) < 3:
        return False
    for p in lib:
        if p == root or p.startswith(root + os.sep):
            return False
    return True


def sweep(ctx, startup=False, aggressive=False, dry=False):
    """-> list of short texts describing what was removed. Safe to call from several places: one sweep at a time."""
    if not _lock.acquire(blocking=False):
        return []
    try:
        return _sweep(ctx, startup, aggressive, dry)
    finally:
        _lock.release()


def _sweep(ctx, startup, aggressive, dry=False):
    """One cleanup pass: (1) jobs left in the clients' Audiograft category, (2) folders left on disk, (3) half-built files in the work folder."""
    cfg, db, now, done = ctx.cfg(), ctx.db, time.time(), []
    if startup and not dry:
        from . import finalize
        try:
            finalize.recover_interrupted_swaps(ctx)          # first, make sure no film is missing from the library
        except Exception as e:  # noqa: BLE001
            log.warning("janitor: swap recovery failed: %s", e)
    need, busy = _needed(db)
    rows = {(r["client"], r["dl_id"]): r for r in db.dl_rows()}

    def protected(client, i):
        """True if this download is needed right now, or was started so recently that its file may still be about to be used."""
        r = rows.get((client, i))
        if r and not r["released"] and now - (r["started"] or 0) < RECENT:
            return True
        return (client, i) in need or bool(r and not r["released"] and r["item_key"] in busy)

    def old_enough(client, i, finished):
        """True if a finished job may be removed (a recent one is left alone, unless at start-up, when the drive is full, or when it is already marked unneeded)."""
        r = rows.get((client, i))
        if r and r["released"]:
            return True
        if not r and (startup or aggressive):
            return not finished or now - finished > MIN_AGE      # unknown to Audiograft: only when it is not brand new
        return bool(finished and now - finished > MIN_AGE)

    def drop(client, i, label):
        """Remove one job (and its files) from its client and note it. A job that cannot be removed stays written down for the next pass."""
        h = {"client": client, "id": i}
        if dry:
            done.append(f"[would remove] {label}")
            return
        if downloads.delete(cfg, [h], "disk cleanup (janitor): " + label[:60]):
            return
        done.append(label)

    # 1) what the download clients still hold in Audiograft's own category
    sab = cfg.get("sabnzbd") or {}
    if sab.get("enabled") and sab.get("url") and _own_category(sab.get("category")):
        try:
            for j in downloads.sab_client(cfg).jobs(_own_category(sab["category"])):
                i = str(j["id"])
                if protected("sab", i):
                    continue
                if j["where"] == "queue" and not (startup or aggressive or (rows.get(("sab", i)) or {}).get("released")):
                    continue
                if old_enough("sab", i, j["done"]):
                    drop("sab", i, f"SABnzbd: {(j['name'] or i)[:70]}")
        except Exception as e:  # noqa: BLE001
            log.warning("janitor: SABnzbd not read: %s", e)
    qb = cfg.get("qbittorrent") or {}
    if qb.get("url") and _own_category(qb.get("category")):
        try:
            for t in downloads.qbit_client(cfg).torrents(_own_category(qb["category"])):
                i = t["hash"]
                if protected("qbit", i):
                    continue
                fin = t.get("completion_on") if (t.get("completion_on") or 0) > 0 else None
                if not fin and not (startup or aggressive or (rows.get(("qbit", i)) or {}).get("released")):
                    continue
                if old_enough("qbit", i, fin):
                    drop("qbit", i, f"qBittorrent: {(t.get('name') or i)[:70]}")
        except Exception as e:  # noqa: BLE001
            log.warning("janitor: qBittorrent not read: %s", e)

    # 2) folders left on the disk although the client forgot the job
    rows = {(r["client"], r["dl_id"]): r for r in db.dl_rows()}
    lib = None
    for (client, i), r in rows.items():
        if protected(client, i):
            continue
        root = r["root"]
        if root and os.path.exists(root):
            if not r["released"] and not ((startup or aggressive) and now - (r["started"] or 0) > RECENT):
                continue
            lib = lib if lib is not None else _library_paths(ctx, cfg)
            if not _safe_root(root, lib):
                log.warning("janitor: %s left alone (it contains library files)", root)
                continue
            if dry:
                done.append(f"[would remove] disk: {os.path.basename(root)[:70]}")
                continue
            try:
                db.add_history(r["item_key"], "download_removed",
                               f"{(r['title'] or os.path.basename(root))[:90]} | folder removed by the disk cleanup (janitor) | by janitor.py:_sweep")
                shutil.rmtree(root) if os.path.isdir(root) else os.remove(root)
                done.append(f"disk: {os.path.basename(root)[:70]}")
            except OSError as e:
                log.warning("janitor: could not remove %s: %s", root, e)
                continue
        if not r["released"] and not dry:
            db.dl_release(client, i)
        if not (root and os.path.exists(root)) and (r["released"] or 0) and now - r["released"] > 3 * 86400 and not dry:
            db.dl_forget(r["ref"])

    # 3) half-assembled files in the work folder
    work = (cfg["after"].get("work_dir") or "").strip()
    if work and os.path.isdir(work) and not busy:
        for n in os.listdir(work):
            p = os.path.join(work, n)
            if ".audiograft-tmp" in n and os.path.isfile(p) and (startup or now - os.path.getmtime(p) > 3600):
                try:
                    os.remove(p)
                    done.append(f"work folder: {n[:70]}")
                except OSError:
                    pass
    if done and not dry:
        ctx.log(None, f"Disk cleanup: {len(done)} leftover(s) removed ({'; '.join(done[:3])}{' ...' if len(done) > 3 else ''})")
        db.add_history(None, "cleanup", f"{len(done)} leftover download(s) removed")
    return done
