"""Writes go/internal/planner/testdata/golden_planner.json.gz: random situations and what the PYTHON planner decides.
Run from the repository root:  python3 go/testdata/gen_golden_planner.py [cases]"""
import gzip, json, os, random, sys

sys.path.insert(0, os.getcwd())
from audiograft import media, prefs  # noqa: E402

N = int(sys.argv[1]) if len(sys.argv) > 1 else 3000
rnd = random.Random(20261214)
CLS = ["truehd_atmos", "truehd", "dtshd_ma", "dts_x", "flac", "ddp_atmos", "ddp", "ac3", "dts", "aac", "opus", "pcm", "dtshd_hra"]
LANG = ["eng", "fre", "spa", "und", "jpn"]
CODEC = ["h264", "hevc", "av1", "vp9", "mpeg2", None]
RES = ["2160p", "1080p", "720p", "sd", None]
HDR = ["sdr", "hdr10", "hdr10plus", "dv", "dv_hdr10plus", "hlg", None]
TITLES = ["Film.2013.2160p.BluRay.REMUX", "Film 2013 Extended 1080p WEB-DL", "Film (2013) Director's Cut 2160p", "Film.2013.Theatrical.1080p",
          "Film.2013.UNRATED.1080p.x264", "Film.2013.Final.Cut.2160p.HDR", "Film.2013.1080p.BluRay", "Film.2013.Special.Edition.1080p", ""]
ORDERS = {"codec_order": CODEC[:5], "resolution_order": RES[:4], "hdr_order": HDR[:6], "edition_order": ["theatrical", "extended", "directors_cut", "final_cut", "special_edition", "uncut", "unrated"],
          "format_order": ["2160p-hdr", "2160p-sdr", "1080p-hdr", "1080p-sdr", "720p", "sd"]}
LEVELS = ["required", "important", "nice"]
FEATS = ["lossless", "dolby_lossless", "dts_lossless", "truehd_atmos", "dts_x", "lossy_spatial", "lossy", "atmos"]
BANS = {"codec_ban": CODEC[:5], "resolution_ban": RES[:4], "hdr_ban": HDR[:6], "edition_ban": ["extended", "uncut"], "format_ban": ["720p", "sd", "2160p-sdr"]}


def track(i):
    cls = rnd.choice(CLS)
    ch = rnd.choice([2, 6, 8, 6, 8, 1])
    return media.AudioTrack(ordinal=i, index=i + 1, codec=cls.split("_")[0], cls=cls, channels=ch, lang=rnd.choice(LANG),
                            title=rnd.choice(["", "", "", "Commentary", "Audio description", "Main"]),
                            bitrate=rnd.choice([0, 192000, 448000, 640000, 1509000, 3500000, 4500000, 6000000]),
                            confirmed=rnd.random() < .8, features=[])


def tdict(t):
    return {"ordinal": t.ordinal, "index": t.index, "codec": t.codec, "cls": t.cls, "channels": t.channels, "lang": t.lang, "title": t.title,
            "default": False, "bitrate": t.bitrate, "confirmed": t.confirmed, "features": list(t.features)}


def video():
    v = {"codec": rnd.choice(CODEC), "res": rnd.choice(RES), "hdr": rnd.choice(HDR)}
    if rnd.random() < .7:
        v["kbps"] = rnd.choice([0, 4000, 9000, 15000, 25000, 40000, 60000])
    if rnd.random() < .15:
        v["dv"] = {"profile": 7}
    if rnd.random() < .1:
        v["hdr10plus"] = True
    return v


def source(sid, cur=False):
    return {"id": sid, "kind": "current" if cur else "release", "title": rnd.choice(TITLES), "video": video(),
            "tracks": [track(i) for i in range(rnd.randint(1, 4))], "size_gb": rnd.choice([0, 8.4, 15.2, 33.0, 61.75, 80.05]),
            "penalty": rnd.choice([0.0, 0.0, 0.25, 1.5]), "raw": {"customFormatScore": rnd.choice([None, -50, 0, 120, 800, 2600])},
            **({"video_blocked": rnd.choice([["score -10000"], ["upscale in the name"]])} if (not cur and rnd.random() < .12) else {}),
            "duration": 7200.0 if cur else None}


def make_prefs():
    p = {"video": {}, "audio": {}, "fallback": rnd.choice(["keep_current", "keep_current", "best_effort"])}
    v = p["video"]
    for k, o in ORDERS.items():
        if rnd.random() < .6:
            x = o[:]
            rnd.shuffle(x)
            v[k] = x[:rnd.randint(1, len(x))]
        if rnd.random() < .4:
            v[k.replace("_order", "_level")] = rnd.choice(LEVELS)
    for k, o in BANS.items():
        if rnd.random() < .25:
            v[k] = rnd.sample(o, rnd.randint(1, min(2, len(o))))
    if rnd.random() < .3:
        v["min_mbps"] = rnd.choice([0, 5, 10])
    if rnd.random() < .3:
        v["max_mbps"] = rnd.choice([0, 30, 50])
    if rnd.random() < .2:
        v["min_kbps"] = 6000
    if rnd.random() < .2:
        v["max_kbps"] = 45000
    if rnd.random() < .3:
        v["kbps_level"] = rnd.choice(LEVELS)
    if rnd.random() < .2:
        v["max_gb"] = rnd.choice([0, 40, 70])
    if rnd.random() < .3:
        v["never_downgrade"] = rnd.random() < .5
    if rnd.random() < .5:
        v["remux_cap"] = {"percent": rnd.choice([30, 50, 70]), "rules": [{"codec": rnd.choice(["any", "hevc", "h264"]), "hdr": rnd.choice(["any", "sdr", "hdr"]),
                                                                   **({"percent": rnd.choice([20, 40, 90])} if rnd.random() < .8 else {})} for _ in range(rnd.randint(0, 2))]}
    a = p["audio"]
    langs = rnd.sample(["original", "eng", "fre", "spa"], rnd.randint(0, 3))
    if langs:
        a["languages"] = langs
    if langs and rnd.random() < .7:
        a["kinds"] = {lg: rnd.sample(["lossless_spatial", "lossless", "lossy_spatial", "lossy"], rnd.randint(0, 3)) for lg in langs if rnd.random() < .8}
    if rnd.random() < .2:
        a["pair_lossless"] = True
    a["requirements"] = [{"language": rnd.choice(["original", "eng", "fre"]), "feature": rnd.choice(FEATS), **({"level": rnd.choice(LEVELS)} if rnd.random() < .7 else {})}
                         for _ in range(rnd.randint(0, 2))]
    if rnd.random() < .3:
        a["remove_codecs"] = rnd.sample(["opus", "aac", "mp3", "dts"], rnd.randint(1, 2))
    if rnd.random() < .3:
        a["remove_languages"] = rnd.sample(["spa", "jpn", "eng", "fre"], rnd.randint(1, 2))
    if rnd.random() < .3:
        a["keep_original_language"] = rnd.random() < .5
    return p


def arr_score(src_id, tracks):
    """Deterministic stand-in for Radarr/Sonarr: the same formula is written in the Go test."""
    s = len(src_id) * 7 + sum(prefs.CLASS_RANK.get(t.cls, 0) * 50 + t.channels * 3 + (t.bitrate // 100000) for t in tracks)
    return None if s % 11 == 0 else s - 400


def run(case):
    P, orig = case["prefs"], case["orig"]
    cur = dict(case["current"])
    cands = [dict(c) for c in case["candidates"]]
    for s in [cur] + cands:
        s["tracks"] = [media.AudioTrack(**t) for t in s["tracks"]]
        s["video"] = dict(s["video"])
    o = case["opts"]
    scorer = (lambda src, tracks: (arr_score(src["id"], tracks), "x")) if o["scorer"] else None
    trace = []
    plan, why = prefs.plan(P, orig, cur, cands, scorer=scorer, arr_weight=o["arr_weight"] if scorer else 0, min_score=o["min_score"],
                           no_lower=o["no_lower"], size_caps=o["size_caps"], trace=trace)
    if plan:
        plan = {k: v for k, v in plan.items() if not k.startswith("_")}
    return {"plan": plan, "why": why, "trace": trace}


cases = []
for n in range(N):
    big = rnd.random() < .04
    ncand = rnd.randint(14, 20) if big else rnd.choice([0, 1, 2, 3, 4, 5, 6, 8])
    cur = source("current", True)
    cands = [source(f"g{n}-{i}" + rnd.choice(["", "Z", "a"])) for i in range(ncand)]
    if cands and rnd.random() < .3:                      # exact duplicates, as when several indexers offer the same release
        d = json.loads(json.dumps(cands[0], default=tdict)) if False else None
    o = {"scorer": rnd.random() < .6, "arr_weight": rnd.choice([0, 5, 10.5, 20]), "min_score": rnd.choice([None, None, 0, 300]),
         "no_lower": rnd.random() < .4, "size_caps": rnd.choice([None, None, {"2160p": {"ref": 60.0}, "1080p": {"ref": 25.0}}, {"2160p": {"ref": 0.0}}])}
    case = {"prefs": make_prefs(), "orig": rnd.choice(["eng", "fre", "jpn", "und"]), "current": cur, "candidates": cands, "opts": o}
    for s in [case["current"]] + case["candidates"]:
        s["tracks"] = [tdict(t) for t in s["tracks"]]
    case["want"] = run(json.loads(json.dumps(case)))
    cases.append(case)

n_plan = sum(1 for c in cases if c["want"]["plan"])
n_arr = sum(1 for c in cases if c["want"]["plan"] and "arr_score" in c["want"]["plan"])
print(f"{len(cases)} cases, {n_plan} with a plan, {n_arr} with a predicted score; reasons:",
      sorted({c['want']['why'].split(' (')[0][:40] for c in cases})[:12])
out = os.path.join("go", "internal", "planner", "testdata")
os.makedirs(out, exist_ok=True)
with gzip.open(os.path.join(out, "golden_planner.json.gz"), "wt") as f:
    json.dump(cases, f)
