"""Auto-fill the preference menu from what Radarr/Sonarr already know (quality profile, size limits, custom formats)."""
import copy
from collections import Counter

from . import releases

AUDIO_FEATURE = {"truehd_atmos": "truehd_atmos", "ddp_atmos": "ddp_atmos", "dts_x": "dts_x", "truehd": "lossless",
                 "dtshd_ma": "lossless", "flac": "lossless"}


def _order(scores, default):
    """Preference order from usage scores: most used first, then the defaults."""
    pos = [k for k, v in sorted(scores.items(), key=lambda kv: -kv[1]) if v > 0]
    return pos + [d for d in default if d not in pos]


def suggest(summary, current):
    """-> (patch for settings['preferences'], explanatory notes). Only positive custom-format scores count."""
    notes, video = [], {}
    p = copy.deepcopy(current)
    codec, hdr, audio = Counter(), Counter(), Counter()
    for name, score in summary["formats"]:
        if score <= 0:
            continue
        v = releases.parse_title(name)
        if v["video"]["codec"] in ("av1", "hevc", "h264"):
            codec[v["video"]["codec"]] += score
        if v["video"]["hdr"] != "sdr":
            hdr[v["video"]["hdr"]] += score
        for a in v["audio"]:
            if a["cls"] in AUDIO_FEATURE:
                audio[AUDIO_FEATURE[a["cls"]]] += score
    notes.append(f"Quality profile used: '{summary['name']}'")
    if summary["resolutions"]:
        video["resolution_order"] = summary["resolutions"]
        notes.append("Resolutions allowed by the profile: " + ", ".join(summary["resolutions"]))
    if summary["max_kbps"]:
        video["max_mbps"] = round(summary["max_kbps"] / 1000, 1)
        notes.append(f"Size limit of the profile is about {video['max_mbps']} Mb/s (video + audio)")
    if summary["min_kbps"]:
        video["min_mbps"] = round(summary["min_kbps"] / 1000, 1)
    if codec:
        video["codec_order"] = _order(codec, p["video"]["codec_order"])
        notes.append("Codec order from your custom-format scores: " + " > ".join(video["codec_order"]))
    if hdr:
        video["hdr_order"] = _order(hdr, p["video"]["hdr_order"])
        notes.append("HDR order from your custom-format scores: " + " > ".join(video["hdr_order"]))
    patch = {"video": video}
    if audio:
        top = max(audio.values())
        patch["audio"] = {"requirements": [
            {"language": "original", "feature": f, "level": "important" if s >= top * 0.5 else "nice"}
            for f, s in sorted(audio.items(), key=lambda kv: -kv[1])]}
        notes.append("Audio wishes from your custom-format scores: " + ", ".join(f for f, _ in audio.most_common()))
    else:
        notes.append("No audio custom formats with a positive score were found: audio wishes left as they were")
    notes.append("These are suggestions read from Radarr/Sonarr. Review and edit them in Preferences.")
    return patch, notes


def most_used_profile(items):
    """The quality profile used by the most files."""
    c = Counter(i["profile_id"] for i in items if i.get("profile_id"))
    return c.most_common(1)[0][0] if c else None
