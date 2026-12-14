"""Building the final file with MKVToolNix. Streams are copied bit for bit - nothing is decoded or re-encoded,
so Dolby Vision, HDR10+, Atmos and DTS:X data stay exactly as they were."""
import json
import re
import subprocess

from . import tools


class MuxError(Exception):
    """mkvmerge failed."""
    pass


def audio_ids(path):
    """mkvmerge track ids of the audio tracks, in file order."""
    p = subprocess.run([tools.exe("mkvmerge"), "-J", path], capture_output=True, encoding="utf-8", errors="replace")
    if p.returncode == 2:
        raise MuxError(f"mkvmerge cannot read {path}: {p.stdout[:200]}{p.stderr[:200]}")
    return [t["id"] for t in json.loads(p.stdout)["tracks"] if t["type"] == "audio"]


def video_ids(path):
    """Track ids of the video streams of a file (from mkvmerge)."""
    p = subprocess.run([tools.exe("mkvmerge"), "-J", path], capture_output=True, encoding="utf-8", errors="replace")
    if p.returncode == 2:
        raise MuxError(f"mkvmerge cannot read {path}: {p.stdout[:200]}{p.stderr[:200]}")
    return [t["id"] for t in json.loads(p.stdout)["tracks"] if t["type"] == "video"]


def build_command(out, base, base_keep, donors, order=None, base_names=None):
    """base_keep: list of audio ordinals of the base file to keep (None = all).
    donors: [{'path', 'ids':[mkvmerge ids], 'delay_ms':[..], 'scale':(n,d)|None, 'lang':[..], 'name':[..]}]"""
    cmd = [tools.exe("mkvmerge"), "--gui-mode", "-o", out]
    if base_keep is not None:
        ids = audio_ids(base)
        cmd += ["--audio-tracks", ",".join(str(ids[o]) for o in base_keep)]
    if base_names:                                    # tracks of the base file that have no name get one ("English TrueHD Atmos 7.1")
        bids = audio_ids(base)
        for o, nm in sorted(base_names.items()):
            if nm and o < len(bids) and (base_keep is None or o in base_keep):
                cmd += ["--track-name", f"{bids[o]}:{nm}"]
    cmd.append(base)
    for d in donors:
        cmd += ["--no-video", "--no-subtitles", "--no-buttons", "--no-attachments", "--no-chapters",
                "--no-global-tags", "--no-track-tags", "--audio-tracks", ",".join(str(i) for i in d["ids"])]
        for i, tid in enumerate(d["ids"]):
            sync = f"{tid}:{int(round(d['delay_ms'][i]))}"
            if d.get("scale"):
                sync += f",{d['scale'][0]}/{d['scale'][1]}"
            cmd += ["--sync", sync, "--default-track-flag", f"{tid}:0"]
            if d.get("lang") and d["lang"][i] and d["lang"][i] != "und":
                cmd += ["--language", f"{tid}:{d['lang'][i]}"]
            if d.get("name") and d["name"][i]:
                cmd += ["--track-name", f"{tid}:{d['name'][i]}"]
        cmd.append(d["path"])
    if order:
        # order = [(file index, track id)] of the audio tracks, best first (file 0 = base, 1.. = donors).
        # The video stays first, then the audio in your language priority; the first audio track is the default.
        vids = video_ids(base)
        cmd += ["--track-order", ",".join([f"0:{v}" for v in vids] + [f"{f}:{t}" for f, t in order])]
        first = order[0]
        if first[0] == 0:
            cmd[cmd.index(base):cmd.index(base)] = ["--default-track-flag", f"{first[1]}:1"]
    return cmd


def run(cmd, progress=None):
    """Run mkvmerge, reporting its progress. Exit code 2 (error) raises MuxError with the last lines; 1 (warnings) is returned."""
    tail = []
    with subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, encoding="utf-8", errors="replace") as p:
        for line in p.stdout:
            m = re.match(r"#GUI#progress (\d+)%", line)
            if m and progress:
                progress(int(m.group(1)))
            elif line.strip():
                tail.append(line.strip())
                tail = tail[-8:]
        code = p.wait()
    if code == 2:
        raise MuxError("mkvmerge failed: " + " | ".join(tail))
    return code, [l for l in tail if "warning" in l.lower()]
