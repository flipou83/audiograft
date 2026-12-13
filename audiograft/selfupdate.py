"""Update Audiograft's own code from GitHub without touching the Docker container.

The new code goes to /config/code (see bootstrap.py), is checked (it must import), then the program restarts
itself. Anything that needs a new image (new Python packages) is refused with a clear message."""
import io
import os
import re
import shutil
import subprocess
import sys
import tarfile
import threading

import requests

REPO = "flipou83/audiograft"
URL = f"https://codeload.github.com/{REPO}/tar.gz/refs/heads/main"


class UpdateError(Exception):
    """The update could not be done (nothing was changed)."""
    pass


class NeedsImage(UpdateError):
    """The update needs new Python packages: it cannot be installed from the page, the image must be rebuilt."""
    pass


def image_dir():
    """Where the code built into the Docker image lives."""
    return os.environ.get("AUDIOGRAFT_IMAGE_DIR", "/app")


def overlay_dir():
    """Where downloaded updates are stored (inside the config volume)."""
    return os.path.join(os.environ.get("AUDIOGRAFT_CONFIG_DIR", "/config"), "code")


def image_version():
    """Version of the code built into the image."""
    try:
        with open(os.path.join(image_dir(), "audiograft", "__init__.py"), encoding="utf-8") as f:
            found = re.search(r'VERSION\s*=\s*"([^"]+)"', f.read())
        return found.group(1) if found else None
    except OSError:
        return None


def has_overlay():
    """True when a downloaded update is in use."""
    return os.path.isdir(overlay_dir())


def _download():
    """Download the newest code of the repository (a tar.gz) from GitHub."""
    r = requests.get(URL, timeout=(10, 120))
    if not r.ok:
        raise UpdateError(f"GitHub answered HTTP {r.status_code}")
    return r.content


def install(download=None):
    """Download, check and put in place the newest code. Returns its version. Does not restart."""
    try:
        data = (download or _download)()
    except requests.RequestException as e:
        raise UpdateError(f"Could not download from GitHub: {e}") from e
    ov = overlay_dir()
    new = ov + ".new"
    shutil.rmtree(new, ignore_errors=True)
    os.makedirs(new)
    req = None
    try:
        with tarfile.open(fileobj=io.BytesIO(data), mode="r:gz") as t:
            for m in t.getmembers():
                if not m.isfile() or "/" not in m.name:
                    continue
                rel = m.name.split("/", 1)[1]
                if rel == "requirements.txt":
                    req = t.extractfile(m).read().decode("utf-8", "replace")
                elif rel.startswith("audiograft/") and ".." not in rel.split("/"):
                    dest = os.path.join(new, rel)
                    os.makedirs(os.path.dirname(dest), exist_ok=True)
                    with open(dest, "wb") as f:
                        f.write(t.extractfile(m).read())
        init = os.path.join(new, "audiograft", "__init__.py")
        if not os.path.exists(init):
            raise UpdateError("The downloaded file does not contain Audiograft")
        try:
            with open(os.path.join(image_dir(), "requirements.txt"), encoding="utf-8") as f:
                mine = f.read()
        except OSError:
            mine = None
        if req is not None and mine is not None and req.split() != mine.split():
            raise NeedsImage("This update needs new components: wait for the green check in GitHub Actions, "
                             "then recreate the app once (this one cannot be installed from the page)")
        p = subprocess.run([sys.executable, "-I", "-c", "import sys;sys.path.insert(0,sys.argv[1]);import audiograft.web",
                            new], capture_output=True, text=True, timeout=90, cwd="/")
        if p.returncode:
            raise UpdateError("The new code does not start, nothing was changed: " + (p.stderr.strip().splitlines() or ["?"])[-1])
        with open(init, encoding="utf-8") as f:
            found = re.search(r'VERSION\s*=\s*"([^"]+)"', f.read())
        if not found:
            raise UpdateError("The downloaded code has no version number: nothing was changed")
        version = found.group(1)
        with open(os.path.join(new, "BASE"), "w", encoding="utf-8") as f:
            f.write(image_version() or "")
        shutil.rmtree(ov + ".old", ignore_errors=True)
        if os.path.isdir(ov):
            os.replace(ov, ov + ".old")
        os.replace(new, ov)
        return version
    except tarfile.TarError as e:
        raise UpdateError(f"The downloaded file is not readable: {e}") from e
    finally:
        shutil.rmtree(new, ignore_errors=True)


def reset():
    """Remove the downloaded update: the program returns to the version built into the image."""
    shutil.rmtree(overlay_dir(), ignore_errors=True)


def restart(delay=1.5):
    """Start again in the same process (the container keeps running)."""
    def go():
        """Replace the running process by a fresh start (same container, new code)."""
        os.execv(sys.executable, [sys.executable, os.path.join(image_dir(), "bootstrap.py")])
    threading.Timer(delay, go).start()
