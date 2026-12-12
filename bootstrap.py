"""Start Audiograft. If a newer copy of the code was installed from the page (button "Update"), it lives in
/config/code and is used instead of the code built into the image. When the image itself is newer, that copy is dropped."""
import importlib
import os
import re
import runpy
import shutil
import sys

IMG = os.path.dirname(os.path.abspath(__file__))
CONF = os.environ.get("AUDIOGRAFT_CONFIG_DIR", "/config")
OV = os.path.join(CONF, "code")


def _version(root):
    try:
        with open(os.path.join(root, "audiograft", "__init__.py"), encoding="utf-8") as f:
            return re.search(r'VERSION\s*=\s*"([^"]+)"', f.read()).group(1)
    except Exception:  # noqa: BLE001
        return None


def _overlay_ok():
    if not os.path.isdir(OV):
        return False
    try:
        with open(os.path.join(OV, "BASE"), encoding="utf-8") as f:
            base = f.read().strip()
    except OSError:
        base = None
    if base != _version(IMG) or not _version(OV):
        print("Audiograft: the image is newer than the installed update, using the image's code", flush=True)
        shutil.rmtree(OV, ignore_errors=True)
        return False
    return True


if _overlay_ok():
    sys.path.insert(0, OV)
    try:
        importlib.import_module("audiograft.web")
        print(f"Audiograft: running the updated code ({_version(OV)})", flush=True)
    except Exception as e:  # noqa: BLE001
        print(f"Audiograft: the updated code does not start ({e}); back to the image's code", flush=True)
        for m in [k for k in sys.modules if k == "audiograft" or k.startswith("audiograft.")]:
            del sys.modules[m]
        sys.path.remove(OV)
        shutil.rmtree(OV + ".broken", ignore_errors=True)
        os.replace(OV, OV + ".broken")

runpy.run_module("audiograft", run_name="__main__", alter_sys=True)
