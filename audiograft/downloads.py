"""Getting a release onto disk: qBittorrent (torrents) or SABnzbd (Usenet), and deciding which one to prefer."""
import logging
import os
import re
import time
import traceback

from . import prowlarr as prowlarrmod, qbit as qbmod, sab as sabmod
from .config import map_path


log = logging.getLogger("audiograft.downloads")
REG = {"db": None}                       # set at start-up: where every started download is written down


class DownloadError(Exception):
    """A download could not be started, or failed, or stalled."""
    pass


class TooSlow(DownloadError):
    """A torrent would take too long (see settings download.torrent_max_minutes): it is dropped, not started again."""
    pass


class NoSpace(DownloadError):
    """The download drive does not have room (and waiting did not help)."""
    pass


# What wait_done tells the page while it waits (the step names). phase_of() turns them into 'queued' / 'download' / 'post'.
STEP_QUEUED, STEP_USENET, STEP_POST, STEP_TORRENT = "Queued in SABnzbd", "Downloading (Usenet)", "Unpacking / repairing", "Downloading (torrent)"


def phase_of(text):
    """'queued' (not started), 'post' (unpacking/repairing: no exact ETA) or 'download' (bytes are arriving)."""
    return "post" if text == STEP_POST else "queued" if text == STEP_QUEUED else "download"


def attach(db):
    """Give this module the database where started downloads are written down."""
    REG["db"] = db


def _note(handle, item, title, raw, guid=None):
    """Write a freshly started download down (client, id, item, release, name, size). The release id lets a restart find it again."""
    db = REG["db"]
    if db and handle:
        try:
            db.dl_add(handle["client"], handle["id"], (item or {}).get("key"), title, (raw.get("size") or 0) / 1073741824,
                      guid or raw.get("guid"))
        except Exception:  # noqa: BLE001
            log.exception("could not write the download down")


def _root(handle, path):
    """Remember where the finished download sits on disk."""
    db = REG["db"]
    if db and path:
        try:
            db.dl_root(handle["client"], handle["id"], path)
        except Exception:  # noqa: BLE001
            pass


def free_gb(cfg, protocol):
    """Free GB on the drive of the client that will receive this protocol, or None if unknown."""
    try:
        return (sab_client(cfg) if protocol == "usenet" else qbit_client(cfg)).free_gb()
    except Exception:  # noqa: BLE001
        return None


def ensure_space(cfg, raw, evict=None, sweep=None, say=None, timeout=1800, reserve_gb=20):
    """Do not start a download that would fill the disk: free what can be freed, wait for the rest."""
    need = (raw.get("size") or 0) / 1073741824 + reserve_gb
    t0, evicted = time.time(), False
    while True:
        f = free_gb(cfg, raw.get("protocol"))
        if f is None or f >= need:
            return
        if not evicted and evict:
            evicted = True
            evict()
        if sweep:
            try:
                sweep()
            except Exception:  # noqa: BLE001
                log.exception("sweep failed")
        if say:
            say(f"Waiting for disk space on the download drive ({f:.0f} GB free, {need:.0f} GB needed)")
        if time.time() - t0 > timeout:
            raise NoSpace(f"not enough disk space on the download drive ({f:.0f} GB free, {need:.0f} GB needed)")
        time.sleep(30)


def local(cfg, p):
    """Translate a download client's path into the path Audiograft sees (folder translation setting)."""
    return map_path(p, cfg["path_maps"].get("download", []))


def qbit_client(cfg):
    """A qBittorrent client built from the settings."""
    c = cfg["qbittorrent"]
    return qbmod.QBit(c["url"], c["username"], c["password"])


def sab_client(cfg):
    """A SABnzbd client built from the settings."""
    c = cfg["sabnzbd"]
    return sabmod.SAB(c["url"], c["api_key"])


def usable_protocols(cfg, arr, item):
    """Which protocols may be used, best first. 'arr' mode copies the preference you set in Radarr/Sonarr
    (Settings > Profiles > Delay Profiles, including tag-specific profiles)."""
    have = {"usenet": bool(cfg["sabnzbd"]["enabled"] and cfg["sabnzbd"]["url"] and cfg["sabnzbd"]["api_key"]),
            "torrent": bool(cfg["qbittorrent"]["url"])}
    mode = cfg["search"].get("protocol_priority", "arr")
    if mode == "usenet_first":
        order = ["usenet", "torrent"]
    elif mode == "torrent_first":
        order = ["torrent", "usenet"]
    elif mode == "usenet_only":
        order = ["usenet"]
    elif mode == "torrent_only":
        order = ["torrent"]
    else:
        pref, allowed = arr.protocol_policy(item)
        order = [p for p in (pref, "torrent" if pref == "usenet" else "usenet") if p in allowed]
    return [p for p in order if have[p]]


def pick_file(files, item):
    """Choose the real movie/episode among a download's files: the biggest video, not a sample; for a season pack, the episode asked for."""
    vids = [f for f in files if f["name"].lower().endswith(qbmod.VIDEO_EXT) and "sample" not in f["name"].lower()]
    if not vids:
        seen = ", ".join(sorted({os.path.splitext(f["name"])[1].lower() or "(none)" for f in files})[:8]) or "nothing"
        raise DownloadError(f"no video file in the download (files seen: {len(files)}; types: {seen})")
    if item.get("app") == "sonarr" and item.get("season") is not None:
        s, e = item["season"], item["episode"]
        rx = re.compile(rf"s0*{s}[ ._-]?e0*{e}(?!\d)|(?<!\d){s}x0*{e}(?!\d)", re.I)
        m = [f for f in vids if rx.search(os.path.basename(f["name"]))]
        if m:
            return max(m, key=lambda f: f["size"])
        if len(vids) == 1:
            return vids[0]
        raise DownloadError("episode not found inside the season pack")
    return max(vids, key=lambda f: f["size"])


def _qbit_path(cfg, q, h, fname):
    """Local path of a finished torrent file (qBittorrent may still name it .!qB while moving)."""
    t = q.one(h)
    p = os.path.join(local(cfg, t["save_path"]), fname)
    for cand in (p, p + ".!qB"):
        if os.path.exists(cand):
            return cand
    return p


def prowlarr_client(cfg):
    """A Prowlarr client built from the settings."""
    c = cfg["prowlarr"]
    return prowlarrmod.Prowlarr(c["url"], c["api_key"])


def grab_via_prowlarr(cfg):
    """True when the download must be handed to Prowlarr's own client (setting `grab_via`), False when Audiograft sends it itself (default)."""
    mode = cfg["search"].get("grab_via", "auto")
    have = cfg["prowlarr"]["enabled"] and cfg["prowlarr"]["url"]
    return bool(have and mode in ("auto", "prowlarr"))


def _start_via_prowlarr(cfg, raw, item, title):
    """Prowlarr sends the release to the download client configured in Prowlarr; we then find it there by name."""
    import time as _t
    t0 = _t.time()
    prowlarr_client(cfg).grab({"guid": raw.get("guid"), "indexerId": raw.get("indexerId")})
    same = lambda n: prowlarrmod.same_name(n, title)  # noqa: E731
    if raw.get("protocol") == "usenet":
        return {"client": "sab", "id": sab_client(cfg).find_by_name(same, t0)}
    q = qbit_client(cfg)
    h = q.find_by_name(same, t0)
    files = q.wait_files(h)
    f = pick_file(files, item)
    q.only_file(h, files, f["index"])
    return {"client": "qbit", "id": h, "file": f}


def blocked(cfg, protocol):
    """True when the 'Download priority' setting forbids this protocol ('Usenet only' forbids torrents, and the reverse).
    Checked again right before every download, so a release chosen earlier (before the setting was changed) is never started."""
    mode = cfg["search"].get("protocol_priority", "arr")
    return (mode == "usenet_only" and protocol == "torrent") or (mode == "torrent_only" and protocol == "usenet")


def start(cfg, raw, item, title, tag, guid=None):
    """-> handle dict. Starts the download of one release (`guid` = Audiograft's id of the release, written down so that
    the download can be picked up again after a restart)."""
    if blocked(cfg, raw.get("protocol")):
        raise DownloadError("this protocol is turned off in 'Download priority'")
    if raw.get("prowlarr") and grab_via_prowlarr(cfg):
        hd = _start_via_prowlarr(cfg, raw, item, title)
        _note(hd, item, title, raw, guid)
        return hd
    url = raw.get("downloadUrl") or raw.get("magnetUrl")
    if not url:
        raise DownloadError("release has no download link")
    if raw.get("protocol") == "usenet":
        hd = {"client": "sab", "id": sab_client(cfg).add_url(url, cfg["sabnzbd"]["category"], title)}
        _note(hd, item, title, raw, guid)
        return hd
    q = qbit_client(cfg)
    q.add(url, cfg["qbittorrent"]["category"], tag, cfg["qbittorrent"]["save_path"])
    h = q.wait_hash(tag)
    hd = {"client": "qbit", "id": h}
    _note(hd, item, title, raw, guid)            # written down BEFORE the file list: a failure below cannot leave it unknown
    files = q.wait_files(h)
    f = pick_file(files, item)
    q.only_file(h, files, f["index"])
    hd["file"] = f
    return hd


def reattach(cfg, item, guid):
    """After a restart: was this release already being downloaded (or finished downloading) for this file? Looks in the
    list of written-down downloads, checks that the client still has the job, and returns a handle like start() does, or
    None (then the caller starts a new download). Nothing is ever taken from another application's downloads."""
    db = REG["db"]
    row = db.dl_find(item.get("key"), guid) if db and guid else None
    if not row:
        return None
    if blocked(cfg, "usenet" if row["client"] == "sab" else "torrent"):
        delete(cfg, [{"client": row["client"], "id": row["dl_id"]}])      # forbidden since the setting changed: drop it
        return None
    try:
        if row["client"] == "sab":
            st = sab_client(cfg).status(row["dl_id"])
            if st["state"] in ("gone", "failed"):
                return None
            return {"client": "sab", "id": row["dl_id"]}
        q = qbit_client(cfg)
        if not q.one(row["dl_id"]):
            return None
        files = q.files(row["dl_id"])
        f = pick_file(files, item)
        q.only_file(row["dl_id"], files, f["index"])           # harmless if it was already done before the restart
        return {"client": "qbit", "id": row["dl_id"], "file": f}
    except Exception as e:  # noqa: BLE001
        log.warning("could not pick up download %s again: %s", row["dl_id"], e)
        return None


def delete(cfg, handles, why=""):
    """Remove downloads (and their files) from the client. Returns the ones that could not be removed: they stay written
    down, and the janitor tries again. Every removal is written in the History with its reason, so a file that
    disappears can always be traced."""
    failed = []
    for h in handles or []:
        _note_removal(h, why)
        try:
            if h["client"] == "sab":
                sab_client(cfg).delete(h["id"])
            else:
                qbit_client(cfg).delete(h["id"], files=True)
        except Exception as e:  # noqa: BLE001
            log.warning("could not delete download %s: %s", h.get("id"), e)
            failed.append(h)
            continue
        if REG["db"]:
            try:
                REG["db"].dl_release(h["client"], h["id"])
            except Exception:  # noqa: BLE001
                pass
    return failed


def _note_removal(h, why):
    """History line 'download removed' (what, by which step, why)."""
    db = REG["db"]
    if not db:
        return
    try:
        row = next((r for r in db.dl_rows() if r["client"] == h.get("client") and r["dl_id"] == str(h.get("id"))), None)
        title = (row["title"] if row else str(h.get("id")))[:90]
        who = ""
        for fr in traceback.extract_stack()[-6:-1][::-1]:
            if fr.name not in ("delete", "_note_removal"):
                who = f"{os.path.basename(fr.filename)}:{fr.name}"
                break
        db.add_history(row["item_key"] if row else None, "download_removed", f"{title} | {why or 'no reason given'} | by {who}")
    except Exception:  # noqa: BLE001
        pass


def wait_done(cfg, handle, item, progress, stall_s, max_s):
    """Block until the file is fully on disk, return its local path. progress(pct, text) is called while waiting."""
    start_t = last_move = time.time()
    best = -1.0
    if handle["client"] == "sab":
        s = sab_client(cfg)
        while True:
            st = s.status(handle["id"])
            progress(st["progress"] * 100, {"queued": STEP_QUEUED, "downloading": STEP_USENET,
                                              "post": STEP_POST}.get(st["state"], st["state"]))
            if st["state"] == "completed":
                break
            if st["state"] in ("failed", "gone"):
                raise DownloadError(f"SABnzbd: {st['msg']}")
            if st["progress"] > best + 0.001 or st["state"] == "post":
                best, last_move = st["progress"], time.time()
            if time.time() - last_move > stall_s:
                raise DownloadError("Usenet download stalled")
            if time.time() - start_t > max_s:
                raise DownloadError("download took too long")
            time.sleep(5)
        root = local(cfg, st["path"])
        _root(handle, root)
        files = []
        for _try in range(12):                    # SABnzbd may still be moving the folder when it says "completed"
            files = []
            for dp, _, fn in os.walk(root):
                for n in fn:
                    full = os.path.join(dp, n)
                    try:
                        files.append({"name": os.path.relpath(full, root), "size": os.path.getsize(full)})
                    except OSError:
                        pass
            if any(f["name"].lower().endswith(qbmod.VIDEO_EXT) for f in files):
                break
            progress(100, "Waiting for the finished folder")
            time.sleep(5)
        if not os.path.isdir(root):
            raise DownloadError(f"Audiograft cannot see the finished folder '{root}' (SABnzbd says '{st['path']}'): check the folder translation in Settings")
        return os.path.join(root, pick_file(files, item)["name"])
    q = qbit_client(cfg)
    idx = handle["file"]["index"]
    # Speed guard: a torrent is only worth waiting for if it can finish soon. Torrents are the slow, unpredictable
    # protocol: one dead swarm must not block a search slot for days. Two rules (0 disables them):
    #  - nothing at all after `torrent_start_minutes`  -> dead torrent;
    #  - after a minute and a half of measuring, the estimate says more than `torrent_max_minutes` -> too slow.
    D = cfg.get("download", {})
    max_s_t, start_s = (D.get("torrent_max_minutes") or 0) * 60, (D.get("torrent_start_minutes") or 0) * 60
    seen = []                                                       # (time, progress 0-1) readings
    while True:
        t = q.one(handle["id"])
        if not t:
            raise DownloadError("torrent disappeared from qBittorrent")
        fi = next(x for x in q.files(handle["id"]) if x["index"] == idx)
        progress(fi["progress"] * 100, STEP_TORRENT)
        if fi["progress"] >= 0.999 and t["state"] not in ("checkingDL", "checkingResumeData", "moving"):
            break
        if t["state"] in ("error", "missingFiles"):
            raise DownloadError(f"qBittorrent error ({t['state']})")
        if fi["progress"] > best + 0.0005:
            best, last_move = fi["progress"], time.time()
        now = time.time()
        seen = [x for x in seen + [(now, fi["progress"])] if now - x[0] <= 120]
        if start_s and best <= 0.0005 and now - start_t > start_s:
            raise TooSlow(f"torrent dead: nothing received after {int((now - start_t) / 60)} min")
        if max_s_t and len(seen) > 1 and seen[-1][0] - seen[0][0] >= 90 and seen[-1][1] > seen[0][1]:
            rate = (seen[-1][1] - seen[0][1]) / (seen[-1][0] - seen[0][0])         # fraction per second
            left = (1 - fi["progress"]) / rate
            if left > max_s_t:
                raise TooSlow(f"torrent too slow: about {left / 3600:.1f} h left, the limit is {max_s_t // 60} min")
        if now - last_move > stall_s:
            raise DownloadError("torrent download stalled")
        if time.time() - start_t > max_s:
            raise DownloadError("download took too long")
        time.sleep(10)
    try:
        cp = (q.one(handle["id"]) or {}).get("content_path")
        if cp:
            _root(handle, local(cfg, cp))
    except Exception:  # noqa: BLE001
        pass
    return _qbit_path(cfg, q, handle["id"], handle["file"]["name"])


def probe_torrent_header(cfg, raw, item, title, tag, need_bytes, timeout=180):
    """Fetch just the first bytes of a torrent's video file so ffprobe can read its header.
    Returns (local_path, handle). The caller must delete(handle) afterwards."""
    h = start(cfg, raw, item, title, tag)
    q = qbit_client(cfg)
    idx = h["file"]["index"]
    end = time.time() + timeout
    while time.time() < end:
        cur = next(x for x in q.files(h["id"]) if x["index"] == idx)
        if cur["progress"] * cur["size"] >= need_bytes:
            return _qbit_path(cfg, q, h["id"], h["file"]["name"]), h
        time.sleep(4)
    delete(cfg, [h])
    raise DownloadError("not enough data received for a quick look")
