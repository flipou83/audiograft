#!/usr/bin/env python3
"""TEST DOUBLE ONLY. Mimics the small part of mkvmerge that Audiograft uses, using ffmpeg stream copy,
so the pipeline can be tested on machines without MKVToolNix. It is NOT used in production."""
import json
import subprocess
import sys

args = sys.argv[1:]
if args[:1] == ["-J"]:
    j = json.loads(subprocess.run(["ffprobe", "-v", "error", "-print_format", "json", "-show_streams", args[1]],
                                  capture_output=True, text=True).stdout)
    kind = {"audio": "audio", "video": "video", "subtitle": "subtitles"}
    print(json.dumps({"tracks": [{"id": s["index"], "type": kind.get(s["codec_type"], s["codec_type"])}
                                 for s in j["streams"] if s["codec_type"] in kind]}))
    sys.exit(0)

FLAGS = {"--gui-mode", "--no-video", "--no-subtitles", "--no-buttons", "--no-attachments", "--no-chapters",
         "--no-global-tags", "--no-track-tags"}
VALUED = {"-o", "--audio-tracks", "--sync", "--default-track-flag", "--language", "--track-name", "--track-order"}
out, files, opts, i, order = None, [], {}, 0, None
while i < len(args):
    a = args[i]
    if a in FLAGS:
        opts[a] = True
    elif a in VALUED:
        i += 1
        if a == "-o":
            out = args[i]
        elif a == "--track-order":
            order = args[i]
        else:
            opts.setdefault(a, []).append(args[i])
    else:
        files.append((a, opts))
        opts = {}
    i += 1
cmd = ["ffmpeg", "-v", "error", "-y", "-nostdin"]
maps = []
for n, (path, o) in enumerate(files):
    delay = 0.0
    for s in o.get("--sync", []):
        delay = float(s.split(":")[1].split(",")[0]) / 1000.0
    if delay:
        cmd += ["-itsoffset", str(delay)]
    cmd += ["-i", path]
    if "--no-video" not in o:
        maps += ["-map", f"{n}:v?"]
    if "--no-subtitles" not in o:
        maps += ["-map", f"{n}:s?"]
    ids = o.get("--audio-tracks")
    if ids:
        maps += sum([["-map", f"{n}:{t}"] for t in ids[0].split(",")], [])
    else:
        maps += ["-map", f"{n}:a?"]
if order:
    # --track-order F:T,...  -> video first, then the audio in that order (ffprobe index = track id here)
    pairs = [x.split(":") for x in order.split(",")]
    first_audio = [i for i, m in enumerate(maps) if m != "-map" and m.split(":")[-1].isdigit() and not m.endswith("?")]
    specs = [maps[i] for i in first_audio]
    wanted = [f"{f}:{t}" for f, t in pairs if f"{f}:{t}" in specs]
    vids = [m for m in maps[1::2] if m.endswith(":v?")]
    rest = [m for m in maps[1::2] if m not in specs and m not in vids]
    maps = sum([["-map", m] for m in vids + wanted + rest], [])
cmd += maps + ["-c", "copy", "-f", "matroska", out]
r = subprocess.run(cmd, capture_output=True, text=True)
if r.returncode:
    print("Error: " + r.stderr)
    sys.exit(2)
print("#GUI#progress 100%")
