"""Self-diagnosis: looks at every download Audiograft knows about and at the folders it works in, and says in plain
words what is wrong and why. Nothing is changed or removed here (the cleanup is only simulated)."""
import os
import time
import uuid

from . import downloads, janitor
from .config import map_path
from .qbit import VIDEO_EXT


def _row(what, ok, msg):
    return {"what": what, "ok": bool(ok), "message": msg}


def _folder_files(root):
    """(files, total_bytes, videos) of a folder; for a plain file, just itself."""
    if os.path.isfile(root):
        return 1, os.path.getsize(root), [os.path.basename(root)] if root.lower().endswith(VIDEO_EXT) else []
    n, tot, vids = 0, 0, []
    for dp, _, fn in os.walk(root):
        for f in fn:
            n += 1
            try:
                sz = os.path.getsize(os.path.join(dp, f))
            except OSError:
                sz = 0
            tot += sz
            if f.lower().endswith(VIDEO_EXT) and "sample" not in f.lower():
                vids.append(f)
    return n, tot, vids


def write_test(label, folder):
    """Create then delete a tiny file: proves the folder is visible AND writable/deletable from here."""
    if not folder:
        return _row(label, False, "no folder set")
    if not os.path.isdir(folder):
        return _row(label, False, f"Audiograft cannot see '{folder}' (mount it in the container, or fix the folder translation)")
    p = os.path.join(folder, f".audiograft-test-{uuid.uuid4().hex[:8]}")
    try:
        with open(p, "w") as f:
            f.write("x")
        os.remove(p)
    except OSError as e:
        return _row(label, False, f"'{folder}' is visible but not writable/deletable: {e}")
    return _row(label, True, f"'{folder}': visible, can create and delete files")


def audit(ctx):
    """The rows of the report (same shape as the other checks: what / ok / message)."""
    cfg, db, out = ctx.cfg(), ctx.db, []
    sab = cfg.get("sabnzbd") or {}
    maps = cfg["path_maps"].get("download", [])
    if sab.get("enabled") and sab.get("url") and sab.get("api_key"):
        cli = downloads.sab_client(cfg)
        try:
            inc, comp = cli.folders()
            out.append(_row("SABnzbd folders", True, f"incomplete: {inc} · finished: {comp}"))
            if comp:
                loc = map_path(comp, maps)
                out.append(write_test("Finished-downloads folder as Audiograft sees it", loc))
                if loc == comp and not os.path.isdir(comp):
                    out.append(_row("Folder translation", False, f"SABnzbd says '{comp}' and Audiograft has no translation for it: add one in Settings > Folders"))
        except Exception as e:  # noqa: BLE001
            out.append(_row("SABnzbd folders", False, str(e)))
        try:
            jobs = cli.jobs(sab.get("category") or "")
        except Exception as e:  # noqa: BLE001
            jobs = []
            out.append(_row("SABnzbd jobs", False, str(e)))
        need, busy = janitor._needed(db)
        rows = {(r["client"], r["dl_id"]): r for r in db.dl_rows()}
        for j in sorted(jobs, key=lambda j: j.get("done") or 0, reverse=True)[:12]:
            i, name = str(j["id"]), (j["name"] or str(j["id"]))[:60]
            r = rows.get(("sab", i))
            tag = ""
            if r:
                tag = " · asked for by a file still being worked on" if (r["item_key"] in busy and not r["released"]) else \
                      (" · already released (cleanup may remove it)" if r["released"] else "")
            else:
                tag = " · not in Audiograft's list (cleanup cannot know it)"
            if j["where"] == "queue":
                out.append(_row(f"Download: {name}", True, "still in SABnzbd's queue" + tag))
                continue
            if not j.get("path"):
                out.append(_row(f"Download: {name}", False, "finished, but SABnzbd gives no folder" + tag))
                continue
            loc = map_path(j["path"], maps)
            if not os.path.exists(loc):
                out.append(_row(f"Download: {name}", False, f"folder GONE or not visible: SABnzbd '{j['path']}' -> Audiograft '{loc}'" + tag))
                continue
            n, tot, vids = _folder_files(loc)
            exp = (r["size_gb"] if r else 0) or 0
            gb = tot / 1e9
            if not vids:
                out.append(_row(f"Download: {name}", False, f"folder exists but has NO video file ({n} files, {gb:.1f} GB)" + tag))
            elif exp and gb < exp * 0.7:
                out.append(_row(f"Download: {name}", False, f"video present but smaller than expected ({gb:.1f} GB of ~{exp:.1f} GB)" + tag))
            else:
                out.append(_row(f"Download: {name}", True, f"{len(vids)} video file(s), {gb:.1f} GB" + tag))
    elif sab.get("enabled"):
        out.append(_row("SABnzbd", False, "enabled but address or API key missing"))
    # what the cleanup would do right now (nothing is removed)
    for label, kw in (("Cleanup simulation (normal)", {}), ("Cleanup simulation (disk full: aggressive)", {"aggressive": True})):
        try:
            would = janitor.sweep(ctx, dry=True, **kw)
            out.append(_row(label, not would, "would remove nothing" if not would else "WOULD remove: " + "; ".join(would[:5])))
        except Exception as e:  # noqa: BLE001
            out.append(_row(label, False, str(e)))
    # folders Audiograft writes to
    for label, p in (("Work folder", (cfg["after"].get("work_dir") or "").strip()),):
        if p:
            out.append(write_test(label, p))
    # what was removed lately, and why
    rem = db.q("SELECT ts, detail FROM history WHERE event='download_removed' ORDER BY ts DESC LIMIT 8")
    for r in rem:
        out.append(_row("Removed " + time.strftime("%H:%M", time.localtime(r["ts"])), True, r["detail"]))
    if not rem:
        out.append(_row("Removed downloads (journal)", True, "nothing removed since this version was installed"))
    return out
