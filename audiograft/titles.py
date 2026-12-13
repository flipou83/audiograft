"""Release-style names. A combined file gets a name that honestly describes what is inside (video from one
version, audio from others). Radarr/Sonarr read the file name to rate a file, so this is also what lets
them (and us, before we build anything) know what score the combined file would get."""
import re

from . import media

AUDIO_RX = re.compile(
    r"(?i)(?<![A-Za-z0-9])(?:true[-. ]?hd|atmos|dts[-. ]?hd(?:[-. ]?(?:ma|hra))?|dts[-. ]?x|dts[-. ]?es|dts|"
    r"e[-. ]?ac[-. ]?3|dd\+|ddp|dd|ac[-. ]?3|flac|lpcm|pcm|aac|opus|mp3|ma|hra)(?:[-. ]?[1-9]\.[0-9])?(?![A-Za-z0-9])")
HEAD_RX = re.compile(r"(?<!\d)(?:19|20)\d{2}(?!\d)|S\d{1,2}E\d{1,3}", re.I)
GROUP_RX = re.compile(r"-([A-Za-z0-9]+)(\[[^\]]*\])?$")
NOT_GROUPS = {"dl", "rip", "ray", "hd", "ma", "hra", "x", "web"}
RANK = {"truehd_atmos": 9, "dts_x": 8, "truehd": 7, "dtshd_ma": 7, "flac": 6, "pcm": 6, "ddp_atmos": 5,
        "dtshd_hra": 4, "ddp": 3, "dts": 2, "ac3": 2, "aac": 1, "opus": 1, "mp3": 0}
WORDS = {"truehd_atmos": ["TrueHD", "Atmos"], "truehd": ["TrueHD"], "dts_x": ["DTS-X"], "dtshd_ma": ["DTS-HD", "MA"],
         "dtshd_hra": ["DTS-HD", "HRA"], "ddp_atmos": ["DDP", "Atmos"], "ddp": ["DDP"], "dts": ["DTS"],
         "ac3": ["DD"], "flac": ["FLAC"], "pcm": ["LPCM"], "aac": ["AAC"], "opus": ["Opus"], "mp3": ["MP3"]}


def audio_words(tracks, sep=".", kinds=3):
    """The words describing the best audio of a track list, e.g. 'TrueHD.Atmos.7.1' (the best kinds of audio present are named, so every kept track counts for the Radarr/Sonarr score)."""
    seen, out = set(), []
    for t in sorted(tracks, key=lambda t: (RANK.get(t["cls"], 0), t.get("bitrate") or 0), reverse=True):
        if t["cls"] in seen or t["cls"] not in WORDS or len(seen) >= kinds:
            continue
        seen.add(t["cls"])
        w = list(WORDS[t["cls"]])
        lay = media.layout(t.get("channels") or 0)
        if not lay.endswith("ch"):
            w.append(lay)
        out.append(sep.join(w))
    return out


def compose_title(base_title, tracks, kinds=3):
    """base_title: a release name or file name. tracks: [{'cls','channels','bitrate'}] of the combined file.
    The video/source/group words stay, the audio words are replaced."""
    t = re.sub(r"\.(mkv|mp4|m4v)$", "", (base_title or "").strip(), flags=re.I)
    sep = "." if t.count(".") >= t.count(" ") else " "
    m = HEAD_RX.search(t)
    head, tail = (t[:m.start()], t[m.start():]) if m else ("", t)
    group = ""
    gm = GROUP_RX.search(tail)
    if gm and gm.group(1).lower() not in NOT_GROUPS:
        group, tail = gm.group(0), tail[:gm.start()]
    tail = AUDIO_RX.sub("\0", tail)
    tail = re.sub(r"[ ._]*\0[ ._]*(?:\0[ ._]*)*", sep, tail)
    tail = re.sub(r"\[[ ._-]*\]|\([ ._-]*\)", "", tail).strip(" ._-")
    words = audio_words(tracks, sep, kinds)
    name = head + tail + ((sep + sep.join(words)) if words else "") + group
    return re.sub(r"[\\/:*?\"<>|\x00-\x1f]", "", name).strip()
