"""Reading media files: tracks, codecs, Atmos/DTS:X, Dolby Vision, HDR10+, and bit-exact stream hashes."""
import json
import re
import os
import subprocess
from dataclasses import dataclass, field, asdict

from . import langs, tools


class MediaError(Exception):
    """A file could not be read by ffprobe/MediaInfo."""
    pass


def run(cmd, timeout=None):
    """Run an external command and capture its output as text."""
    return subprocess.run(cmd, capture_output=True, encoding="utf-8", errors="replace", timeout=timeout)


# ------------------------------------------------------------------ audio
LOSSLESS = {"truehd", "truehd_atmos", "dtshd_ma", "dts_x", "flac", "pcm"}
PRETTY = {"truehd": "TrueHD", "truehd_atmos": "TrueHD Atmos", "ddp": "DD+", "ddp_atmos": "DD+ Atmos",
          "ac3": "DD", "dtshd_ma": "DTS-HD MA", "dts_x": "DTS:X", "dtshd_hra": "DTS-HD HRA", "dts": "DTS",
          "flac": "FLAC", "pcm": "PCM", "aac": "AAC", "opus": "Opus", "mp3": "MP3", "vorbis": "Vorbis"}


def audio_class(codec, profile="", atmos=False, dts_x=False):
    """Name the audio kind (truehd_atmos, dtshd_ma, ddp, ac3...) from the codec, profile and Atmos/DTS:X flags."""
    p = (profile or "").lower()
    atmos = atmos or "atmos" in p
    dts_x = dts_x or "dts:x" in p or "dts-x" in p
    if codec == "truehd":
        return "truehd_atmos" if atmos else "truehd"
    if codec == "eac3":
        return "ddp_atmos" if atmos else "ddp"
    if codec == "ac3":
        return "ac3"
    if codec == "dts":
        if "ma" in re.findall(r"[a-z]+", p):
            return "dts_x" if dts_x else "dtshd_ma"
        if "hra" in p or "high res" in p:
            return "dtshd_hra"
        return "dts"
    if codec.startswith("pcm"):
        return "pcm"
    return codec  # flac, aac, opus, mp3, vorbis, ...


def features_of(cls):
    """What a class of audio counts as: 'lossless', 'atmos', 'dolby_lossless'... (used by 'I want' requirements)."""
    f = {"any", cls}
    if cls in LOSSLESS:
        f.add("lossless")
    if cls in ("truehd_atmos", "ddp_atmos"):
        f.add("atmos")
    if cls in ("truehd_atmos", "dts_x"):
        f.add("lossless_spatial")      # lossless AND carries the 3D (object) sound: Dolby Atmos in TrueHD, or DTS:X
    if cls == "ddp_atmos":
        f.add("lossy_spatial")         # the compressed Atmos
    if cls not in LOSSLESS:
        f.add("lossy")
    if cls in ("dtshd_ma", "dts_x"):
        f.update(("lossy", "lossy_spatial"))   # its DTS core is inside: it is its own lossy fallback, no separate lossy track needed
    if cls == "dts_x":
        f.add("dts_x")
    if cls.startswith("truehd"):
        f.add("truehd")
    if cls in ("truehd", "truehd_atmos"):
        f.add("dolby_lossless")        # TrueHD family
    if cls in ("dtshd_ma", "dts_x"):
        f.add("dts_lossless")          # DTS-HD MA family
    return f


EDITIONS = ["theatrical", "extended", "directors_cut", "final_cut", "special_edition", "ultimate", "uncut", "unrated"]
_ED_PATTERNS = [("extended", r"\bextended\b"), ("directors_cut", r"\bdirector s? ?cut\b|\bdirectors cut\b"),
                ("final_cut", r"\bfinal cut\b"), ("ultimate", r"\bultimate (cut|edition|version)\b"),
                ("special_edition", r"\bspecial edition\b"), ("uncut", r"\buncut\b"), ("unrated", r"\bunrated\b"),
                ("theatrical", r"\btheatrical\b")]


def edition_of(title):
    """Which cut of the film a release or file name announces. A name that says nothing is the theatrical cut.
    Different cuts have different running times: their sound cannot be mixed."""
    t = re.sub(r"[._'\u2019\-{}\[\]()]+", " ", (title or "").lower())
    for key, pat in _ED_PATTERNS:
        if re.search(pat, t):
            return key
    return "theatrical"


def layout(ch):
    """Channel count as 5.1 / 7.1 text."""
    return {1: "1.0", 2: "2.0", 6: "5.1", 8: "7.1"}.get(ch, f"{ch}ch")


@dataclass
class AudioTrack:
    """One audio track: language, class, channels, bitrate, features, delay."""
    ordinal: int = 0          # position among the audio tracks of the file
    index: int = -1           # ffprobe stream index (used to match exact byte counts)
    codec: str = ""
    cls: str = ""
    channels: int = 0
    lang: str = "und"
    title: str = ""
    default: bool = False
    bitrate: int = 0
    confirmed: bool = True    # False = guessed from a release name only
    features: list = field(default_factory=list)

    def label(self):
        """Readable name of the track ('English TrueHD Atmos 7.1')."""
        return f"{langs.name(self.lang) if self.lang != 'und' else 'Und'} {PRETTY.get(self.cls, self.cls)} {layout(self.channels) if self.channels else ''}".strip()


def _mediainfo_audio(path):
    """Dolby/DTS commercial names are only visible through MediaInfo. Returns one dict per audio track."""
    try:
        out = run([tools.exe("mediainfo"), "--Output=JSON", path], timeout=120).stdout
        tracks = json.loads(out)["media"]["track"]
        return [t for t in tracks if t.get("@type") == "Audio"]
    except Exception:  # noqa: BLE001
        return []


@dataclass
class MediaInfo:
    """What was read from one file: video description, audio tracks, subtitle/chapter counts, duration, size."""
    path: str = ""
    duration: float = 0.0
    size: int = 0
    audio: list = field(default_factory=list)
    video: dict = field(default_factory=dict)
    n_sub: int = 0
    n_attach: int = 0
    n_chapters: int = 0
    container: str = ""

    def summary(self):
        """The track/file description as a dict (for the page and the database)."""
        d = asdict(self)
        d.pop("path", None)
        return d


def drop_cache(path):
    """Tell the system it can forget what it kept in memory of this file (reading 3000+ films to inspect them would
    otherwise fill the server's memory with file cache, which TrueNAS counts as the app's RAM)."""
    try:
        fd = os.open(path, os.O_RDONLY)
        try:
            os.posix_fadvise(fd, 0, 0, os.POSIX_FADV_DONTNEED)
        finally:
            os.close(fd)
    except (OSError, AttributeError):
        pass


def probe(path, with_mediainfo=True, hdr10plus_scan=True, exact=False):
    """Read a file with ffprobe (and MediaInfo for Atmos/DTS:X and HDR details). `exact` also measures the real bytes of each stream."""
    try:
        return _probe(path, with_mediainfo, hdr10plus_scan, exact)
    finally:
        drop_cache(path)


def _probe(path, with_mediainfo=True, hdr10plus_scan=True, exact=False):
    """The real reading; see probe()."""
    r = run([tools.exe("ffprobe"), "-v", "error", "-print_format", "json", "-show_format",
             "-show_streams", "-show_chapters", path], timeout=180)
    if r.returncode != 0 or not r.stdout.strip():
        raise MediaError(f"ffprobe failed: {r.stderr.strip()[:200]}")
    j = json.loads(r.stdout)
    fmt = j.get("format", {})
    mi = _mediainfo_audio(path) if with_mediainfo else []
    info = MediaInfo(path=path, duration=float(fmt.get("duration") or 0), size=int(fmt.get("size") or 0),
                     n_chapters=len(j.get("chapters", [])), container=fmt.get("format_name", ""))
    ordinal = 0
    for s in j.get("streams", []):
        ct = s.get("codec_type")
        if ct == "audio":
            tags = {k.lower(): v for k, v in s.get("tags", {}).items()}
            extra = mi[ordinal] if ordinal < len(mi) else {}
            comm = (extra.get("Format_Commercial_IfAny") or "").lower()
            addf = (extra.get("Format_AdditionalFeatures") or "").lower()
            atmos = "atmos" in comm or "joc" in addf or "atmos" in (s.get("profile") or "").lower()
            dts_x = "xll x" in addf or "dts:x" in comm
            cls = audio_class(s.get("codec_name", ""), s.get("profile", ""), atmos, dts_x)
            br = int(s.get("bit_rate") or tags.get("bps") or 0)
            t = AudioTrack(ordinal=ordinal, index=s.get("index", -1), codec=s.get("codec_name", ""), cls=cls, channels=int(s.get("channels") or 0),
                           lang=langs.norm(tags.get("language")), title=tags.get("title", ""),
                           default=bool(s.get("disposition", {}).get("default")), bitrate=br)
            t.features = sorted(features_of(cls))
            info.audio.append(t)
            ordinal += 1
        elif ct == "video" and not s.get("disposition", {}).get("attached_pic") and not info.video:
            info.video = _video_dict(s, path, hdr10plus_scan)
        elif ct == "subtitle":
            info.n_sub += 1
        elif ct == "attachment":
            info.n_attach += 1
    if info.video and info.duration:
        audio_bps = sum(t.bitrate or _guess_bps(t) for t in info.audio)
        total_bps = (info.size * 8 / info.duration) if info.size else 0
        info.video["kbps"] = max(0, int((total_bps - audio_bps) / 1000))
    if exact and info.duration:
        sizes = exact_sizes(path)           # real bytes per stream: exact bitrates instead of estimates
        for t in info.audio:
            if sizes.get(t.index):
                t.bitrate = int(sizes[t.index] * 8 / info.duration)
        if info.video and sizes.get(info.video.get("index")):
            info.video["kbps"] = int(sizes[info.video["index"]] * 8 / info.duration / 1000)
            info.video["exact"] = True
    return info


def _guess_bps(t):
    """Typical bitrate of an audio class, used when the file does not say."""
    return {"truehd": 3_500_000, "truehd_atmos": 4_500_000, "dtshd_ma": 4_000_000, "dts_x": 4_500_000,
            "ddp": 768_000, "ddp_atmos": 768_000, "ac3": 448_000, "dts": 768_000, "flac": 2_500_000,
            "aac": 192_000, "opus": 128_000}.get(t.cls, 256_000)


# ------------------------------------------------------------------ video
VCODEC = {"av1": "av1", "hevc": "hevc", "h264": "h264", "vp9": "vp9", "mpeg2video": "mpeg2", "vc1": "vc1"}


def resolution_class(w, h):
    """'2160p', '1080p', '720p' or 'sd' from the picture size."""
    if h >= 1900 or w >= 3600:
        return "2160p"
    if h >= 1000 or w >= 1800:
        return "1080p"
    if h >= 700 or w >= 1200:
        return "720p"
    return "sd"


def _video_dict(s, path, scan_frames=True):
    """Describe a video stream: codec, resolution, HDR kind (Dolby Vision profile, HDR10+...), bitrate."""
    dv = None
    for sd in s.get("side_data_list", []):
        t = (sd.get("side_data_type") or "").lower()
        if "dovi" in t or "dolby vision" in t:
            dv = {"profile": sd.get("dv_profile"), "level": sd.get("dv_level"), "rpu": sd.get("rpu_present_flag"),
                  "el": sd.get("el_present_flag"), "bl": sd.get("bl_present_flag"),
                  "compat": sd.get("dv_bl_signal_compatibility_id")}
    frame_dv, hdr10plus = False, False
    if scan_frames:
        r = run([tools.exe("ffprobe"), "-v", "error", "-select_streams", "v:0", "-read_intervals", "%+#3",
                 "-show_frames", "-show_entries", "frame=side_data_list", "-print_format", "json", path], timeout=180)
        txt = r.stdout.lower()
        hdr10plus = "2094-40" in txt or "hdr10+" in txt
        frame_dv = "dolby vision rpu" in txt or "dolby vision metadata" in txt
    transfer = s.get("color_transfer", "")
    hdr = ("dv_hdr10plus" if hdr10plus else "dv") if (dv or frame_dv) else "hdr10plus" if hdr10plus else "hdr10" if transfer == "smpte2084" \
        else "hlg" if transfer == "arib-std-b67" else "sdr"
    w, h = int(s.get("width") or 0), int(s.get("height") or 0)
    return {"index": s.get("index"), "codec": VCODEC.get(s.get("codec_name", ""), s.get("codec_name", "")), "width": w, "height": h,
            "res": resolution_class(w, h), "pix_fmt": s.get("pix_fmt"), "transfer": transfer,
            "primaries": s.get("color_primaries"), "space": s.get("color_space"),
            "dv": dv, "dv_frames": frame_dv, "hdr10plus": hdr10plus, "hdr": hdr,
            "fps": s.get("avg_frame_rate")}


SIGNATURE_KEYS = ("codec", "width", "height", "pix_fmt", "transfer", "primaries", "space", "dv", "dv_frames", "hdr10plus")


def video_signature(v):
    """The video properties that must not change when the file is rebuilt (checked after assembling)."""
    return {k: v.get(k) for k in SIGNATURE_KEYS}


def exact_sizes(path):
    """Bytes of every stream, summed from packet sizes: one fast pass over the file, nothing is decoded."""
    cmd = [tools.exe("ffprobe"), "-v", "error", "-show_entries", "packet=stream_index,size", "-of", "csv=p=0", path]
    totals = {}
    with subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True) as p:
        for line in p.stdout:
            a, _, b = line.strip().partition(",")
            if a.isdigit() and b.isdigit():
                totals[int(a)] = totals.get(int(a), 0) + int(b)
    return totals


def stream_md5(path, kind, ordinal, timeout=None):
    """MD5 of the raw packets of one stream (no decoding) - used to prove nothing changed."""
    sel = f"0:{kind}:{ordinal}"
    r = run([tools.exe("ffmpeg"), "-v", "error", "-nostdin", "-i", path, "-map", sel, "-c", "copy", "-f", "md5", "-"],
            timeout=timeout)
    m = re.search(r"MD5=([0-9a-f]{32})", r.stdout)
    if not m:
        raise MediaError(f"hash failed: {r.stderr.strip()[:200]}")
    return m.group(1)


# ------------------------------------------------------------------ requirements
def lang_matches(track_lang, wanted, orig):
    """True when a track's language is the wanted one ('original' = the film's original language; unknown language only matches the original)."""
    wanted = orig if wanted == "original" else langs.norm(wanted)
    if track_lang == "und":
        return wanted == orig and wanted != "und"
    return wanted != "und" and track_lang == wanted


def satisfies(track, req, orig):
    """True when a track satisfies a requirement (language + feature)."""
    return (lang_matches(track.lang, req["language"], orig)
            and (req["feature"] in track.features or req["feature"] in features_of(track.cls)))


def missing_requirements(tracks, reqs, orig):
    """The requirements that no track of the list satisfies."""
    return [r for r in reqs if not any(satisfies(t, r, orig) for t in tracks)]
