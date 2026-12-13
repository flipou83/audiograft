"""Locate ffmpeg / ffprobe / mkvmerge / mediainfo and keep them up to date inside the container."""
import hashlib
import logging
import os
import platform
import shutil
import subprocess
import tarfile
import tempfile

import requests

from . import config

log = logging.getLogger("audiograft.tools")
FFMPEG_URL = "https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-{arch}-static.tar.xz"


def bin_dir():
    """Folder (inside the config volume) where updated ffmpeg/mkvmerge copies are kept."""
    d = os.path.join(config.config_dir(), "bin")
    os.makedirs(d, exist_ok=True)
    return d


_WORKS = {}


def _runs(path):
    """True when the program starts and prints something (a broken download must not hide the system copy)."""
    try:
        key = (path, os.path.getmtime(path))
        if key not in _WORKS:
            p = subprocess.run([path, "-version"], capture_output=True, text=True, timeout=20)
            _WORKS[key] = p.returncode == 0 and bool((p.stdout or p.stderr).strip())
        return _WORKS[key]
    except Exception:  # noqa: BLE001
        return False


def exe(name):
    """Full path of a tool: our own updated copy first (if it works), then the system one."""
    own = os.path.join(bin_dir(), name)
    if os.path.isfile(own) and os.access(own, os.X_OK) and (name not in ("ffmpeg", "ffprobe") or _runs(own)):
        return own
    found = shutil.which(name)
    if found:
        return found
    raise FileNotFoundError(f"'{name}' is not installed")


def version(name):
    """Version line of an external tool, or 'missing'."""
    try:
        path = exe(name)
        flag = {"mediainfo": "--Version", "ffmpeg": "-version", "ffprobe": "-version"}.get(name, "--version")
        p = subprocess.run([path, flag], capture_output=True, text=True, timeout=20)
        text = (p.stdout or "").strip() or (p.stderr or "").strip()
        line = (text.splitlines() or [""])[0][:80]
        if p.returncode != 0 and not line:
            return f"error: {path} exited with code {p.returncode}"
        return (line or f"error: {path} printed nothing") + (" (updated copy)" if path.startswith(bin_dir()) else "")
    except Exception as e:  # noqa: BLE001
        return f"missing ({e})"


def versions():
    """Versions of all external tools."""
    return {n: version(n) for n in ("ffmpeg", "ffprobe", "mkvmerge", "mediainfo")}


def update_ffmpeg():
    """Download a recent static ffmpeg/ffprobe build into bin_dir()."""
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(platform.machine())
    if not arch:
        return f"ffmpeg: no static build for {platform.machine()}, using the system one"
    url = FFMPEG_URL.format(arch=arch)
    stamp = os.path.join(bin_dir(), "ffmpeg.md5")
    remote = requests.get(url + ".md5", timeout=30).text.split()[0]
    if os.path.exists(stamp) and open(stamp).read().strip() == remote and os.path.exists(os.path.join(bin_dir(), "ffmpeg")):
        return "ffmpeg: already up to date"
    md5 = hashlib.md5()
    with tempfile.NamedTemporaryFile(dir=bin_dir(), suffix=".tar.xz", delete=False) as tmp:
        with requests.get(url, stream=True, timeout=60) as r:
            r.raise_for_status()
            for chunk in r.iter_content(1 << 20):
                md5.update(chunk)
                tmp.write(chunk)
    try:
        if md5.hexdigest() != remote:
            raise RuntimeError("ffmpeg download checksum mismatch")
        with tarfile.open(tmp.name, "r:xz") as tf:
            for m in tf.getmembers():  # only extract the two files we want, never trust paths in the archive
                base = os.path.basename(m.name)
                if m.isfile() and base in ("ffmpeg", "ffprobe"):
                    dst = os.path.join(bin_dir(), base)
                    with tf.extractfile(m) as src, open(dst + ".new", "wb") as out:
                        shutil.copyfileobj(src, out)
                    os.chmod(dst + ".new", 0o755)
                    os.replace(dst + ".new", dst)
        open(stamp, "w").write(remote)
    finally:
        os.unlink(tmp.name)
    return "ffmpeg: updated to the latest static build"


def update_mkvtoolnix():
    """Update MKVToolNix through apt (only when running as root with apt available)."""
    if os.geteuid() != 0 or not shutil.which("apt-get"):
        return "MKVToolNix: automatic update needs root + apt (skipped)"
    cmds = [["apt-get", "update", "-qq"],
            ["apt-get", "install", "-y", "-qq", "--only-upgrade", "mkvtoolnix", "mediainfo"]]
    for c in cmds:
        p = subprocess.run(c, capture_output=True, text=True, timeout=900)
        if p.returncode != 0:
            return f"MKVToolNix: update failed ({p.stderr.strip()[:200]})"
    return "MKVToolNix / MediaInfo: update check done"


def update_all():
    """Update every external tool; returns one message per tool."""
    msgs = []
    for fn in (update_ffmpeg, update_mkvtoolnix):
        try:
            msgs.append(fn())
        except Exception as e:  # noqa: BLE001
            msgs.append(f"{fn.__name__}: failed ({e})")
    return msgs
