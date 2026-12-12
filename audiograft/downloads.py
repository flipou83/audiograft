"""Getting a release onto disk: qBittorrent (torrents) or SABnzbd (Usenet), and deciding which one to prefer."""
import os
import re
import time

from . import prowlarr as prowlarrmod, qbit as qbmod, sab as sabmod
from .config import map_path


class DownloadError(Exception):
    pass


def local(cfg, p):
    return map_path(p, cfg["path_maps"].get("download", []))


def qbit_client(cfg):
    c = cfg["qbittorrent"]
    return qbmod.QBit(c["url"], c["username"], c["password"])


def sab_client(cfg):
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
    vids = [f for f in files if f["name"].lower().endswith(qbmod.VIDEO_EXT) and "sample" not in f["name"].lower()]
    if not vids:
        raise DownloadError("no video file in the download")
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
    t = q.one(h)
    p = os.path.join(local(cfg, t["save_path"]), fname)
    for cand in (p, p + ".!qB"):
        if os.path.exists(cand):
            return cand
    return p


def prowlarr_client(cfg):
    c = cfg["prowlarr"]
    return prowlarrmod.Prowlarr(c["url"], c["api_key"])


def grab_via_prowlarr(cfg):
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


def start(cfg, raw, item, title, tag):
    """-> handle dict. Starts the download of one release."""
    if raw.get("prowlarr") and grab_via_prowlarr(cfg):
        return _start_via_prowlarr(cfg, raw, item, title)
    url = raw.get("downloadUrl") or raw.get("magnetUrl")
    if not url:
        raise DownloadError("release has no download link")
    if raw.get("protocol") == "usenet":
        return {"client": "sab", "id": sab_client(cfg).add_url(url, cfg["sabnzbd"]["category"], title)}
    q = qbit_client(cfg)
    q.add(url, cfg["qbittorrent"]["category"], tag, cfg["qbittorrent"]["save_path"])
    h = q.wait_hash(tag)
    files = q.wait_files(h)
    f = pick_file(files, item)
    q.only_file(h, files, f["index"])
    return {"client": "qbit", "id": h, "file": f}


def delete(cfg, handles):
    for h in handles or []:
        try:
            if h["client"] == "sab":
                sab_client(cfg).delete(h["id"])
            else:
                qbit_client(cfg).delete(h["id"], files=True)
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
            progress(st["progress"] * 100, {"queued": "Queued in SABnzbd", "downloading": "Downloading (Usenet)",
                                              "post": "Unpacking / repairing"}.get(st["state"], st["state"]))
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
        files = []
        for dp, _, fn in os.walk(root):
            for n in fn:
                full = os.path.join(dp, n)
                files.append({"name": os.path.relpath(full, root), "size": os.path.getsize(full)})
        return os.path.join(root, pick_file(files, item)["name"])
    q = qbit_client(cfg)
    idx = handle["file"]["index"]
    while True:
        t = q.one(handle["id"])
        if not t:
            raise DownloadError("torrent disappeared from qBittorrent")
        fi = next(x for x in q.files(handle["id"]) if x["index"] == idx)
        progress(fi["progress"] * 100, "Downloading (torrent)")
        if fi["progress"] >= 0.999 and t["state"] not in ("checkingDL", "checkingResumeData", "moving"):
            break
        if t["state"] in ("error", "missingFiles"):
            raise DownloadError(f"qBittorrent error ({t['state']})")
        if fi["progress"] > best + 0.0005:
            best, last_move = fi["progress"], time.time()
        if time.time() - last_move > stall_s:
            raise DownloadError("torrent download stalled")
        if time.time() - start_t > max_s:
            raise DownloadError("download took too long")
        time.sleep(10)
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
