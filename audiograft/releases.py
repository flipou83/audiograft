"""Understanding a release from its name (cheap) and, optionally, from the first MB of the file (more reliable)."""
import re

from . import langs, media


def _has(rx, text):
    """Case-insensitive regex search."""
    return re.search(rx, text, re.I) is not None


def is_remux(title):
    """True for a release named REMUX (untouched disc video)."""
    return _has(r"\bremux\b", str(title or "").replace("_", "."))


def parse_title(title, languages=None, original="und", custom_formats=None):
    """Best-effort guess of video + main audio track from a release name. Marks audio as unconfirmed."""
    t = f"{title or ''} {' '.join(custom_formats or [])}".replace("_", ".")
    # ---- video
    if _has(r"\bav1\b", t):
        codec = "av1"
    elif _has(r"x265|h[ .]?265|hevc", t):
        codec = "hevc"
    elif _has(r"x264|h[ .]?264|\bavc\b", t):
        codec = "h264"
    elif _has(r"\bvc-?1\b", t):
        codec = "vc1"
    else:
        codec = "unknown"
    res = "2160p" if _has(r"2160p|\b4k\b|\buhd\b", t) else "1080p" if _has(r"1080[pi]", t) else \
        "720p" if _has(r"720p", t) else "sd"
    if _has(r"\bdv\b|dovi|dolby[ .]?vision", t):
        hdr = "dv_hdr10plus" if _has(r"hdr10\+|hdr10plus", t) else "dv"
    elif _has(r"hdr10\+|hdr10plus", t):
        hdr = "hdr10plus"
    elif _has(r"hdr", t):
        hdr = "hdr10"
    else:
        hdr = "sdr"
    # ---- audio (the release name normally describes only the main track)
    web = _has(r"web[ .-]?(dl|rip)|\bamzn\b|\bnf\b|\bdsnp\b|\batvp\b", t)
    atmos = _has(r"atmos", t)
    cls = None
    if _has(r"true[ .-]?hd", t):
        cls = "truehd_atmos" if atmos else "truehd"
    elif _has(r"dts[ .:-]?x\b", t):
        cls = "dts_x"
    elif _has(r"dts[ .-]?hd[ .-]?(ma)?|dts[ .-]?ma", t):
        cls = "dtshd_ma"
    elif _has(r"ddp|dd\+|e[ .-]?ac[ .-]?3|dd[ .]?plus", t):
        cls = "ddp_atmos" if atmos else "ddp"
    elif atmos:
        cls = "ddp_atmos" if web else "truehd_atmos"
    elif _has(r"\bflac\b", t):
        cls = "flac"
    elif _has(r"\bopus\b", t):
        cls = "opus"
    elif _has(r"\bdts\b", t):
        cls = "dts"
    elif _has(r"\bac3\b|\bdd[ .]?[5-7]|dolby[ .]?digital", t):
        cls = "ac3"
    elif _has(r"\baac\b", t):
        cls = "aac"
    ch = 0
    m = re.search(r"(?:truehd|ddp|dd\+|dd|dts(?:[ .-]?hd)?(?:[ .-]?ma)?|atmos|flac|opus|aac|ac3)[ .]?(\d)[ .](\d)", t, re.I)
    if m:
        ch = int(m.group(1)) + int(m.group(2))
    elif cls in ("truehd_atmos", "dts_x"):
        ch = 8
    langs_n = [langs.norm(l.get("name") if isinstance(l, dict) else l) for l in (languages or [])]
    langs_n = [l for l in langs_n if l != "und"]
    lang = langs_n[0] if langs_n else original
    audio = []
    if cls:
        a = media.AudioTrack(ordinal=0, codec=cls, cls=cls, channels=ch, lang=lang, confirmed=False)
        a.features = sorted(media.features_of(cls))
        audio.append(a)
    return {"video": {"codec": codec, "res": res, "hdr": hdr, "kbps": None, "source": "title"},
            "audio": [vars(a) for a in audio],
            "multi": _has(r"\bmulti\b|\bdual\b|\bvff\b|\bvfq\b|\bvfi\b|truefrench", t)}


def apply_probe(view, mi, full=False):
    """Replace guessed values by what the file header really says."""
    v = dict(view)
    pv = mi.video or {}
    if pv:
        hdr = pv.get("hdr") if (full or pv.get("hdr") in ("dv", "dv_hdr10plus", "hdr10", "hlg")) else None
        v["video"] = {**v["video"], "codec": pv.get("codec") or v["video"]["codec"],
                      "res": pv.get("res") or v["video"]["res"],
                      "hdr": hdr or v["video"]["hdr"], "kbps": pv.get("kbps"), "exact": bool(pv.get("exact")), "source": "probe"}
    guessed = {a["cls"] for a in v.get("audio", [])}
    tracks = []
    for t in mi.audio:
        d = vars(t).copy()
        # The header cannot show Atmos: keep the name-based claim when codec family matches
        if not full and t.cls in ("truehd", "ddp") and f"{t.cls}_atmos" in guessed:
            d["cls"] = f"{t.cls}_atmos"
            d["features"] = sorted(media.features_of(d["cls"]))
            d["confirmed"] = False
        else:
            d["confirmed"] = True
        tracks.append(d)
    if tracks:
        v["audio"] = tracks
    v["probed"] = 2 if full else 1
    return v


def mismatch(by_name, measured):
    """What the release NAME claimed and the downloaded FILE really contains, when they differ (short sentences)."""
    out = []
    for f, label in (("codec", "video codec"), ("res", "resolution"), ("hdr", "HDR")):
        a, b = (by_name.get("video") or {}).get(f), (measured.get("video") or {}).get(f)
        if a and b and a != b:
            out.append(f"{label}: name says {a}, file has {b}")
    na = {a.get("cls") for a in by_name.get("audio", []) if a.get("cls")}
    ma = {a.get("cls") for a in measured.get("audio", []) if a.get("cls")}
    if na and ma:
        if na - ma:
            out.append("audio in the name but not in the file: " + ", ".join(sorted(na - ma)))
        if ma - na:
            out.append("audio in the file but not in the name: " + ", ".join(sorted(ma - na)))
    return out


def view_to_tracks(view):
    """Rebuild AudioTrack objects from the stored view of a release."""
    out = []
    for i, d in enumerate(view.get("audio", [])):
        t = media.AudioTrack(**{k: d[k] for k in media.AudioTrack.__dataclass_fields__ if k in d})
        t.ordinal = d.get("ordinal", i)
        out.append(t)
    return out
