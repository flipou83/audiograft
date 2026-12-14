"""Writes golden_scoring.json.gz: scores that the PYTHON Audiograft works out locally, for two made-up scoring systems
(A uses only expressions Go can read, B also uses look-around expressions Go cannot). Run from the repository root:
python3 go/testdata/gen_golden_scoring.py   (needs golden_names.json.gz from gen_golden.py first)"""
import gzip, json, os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", ".."))
os.environ.setdefault("AUDIOGRAFT_CONFIG_DIR", "/tmp/audiograft-golden")
from audiograft import scoring, penalties, releases

R = random.Random(77)


def spec(impl, value=None, negate=False, required=False, **fields):
    f = dict(fields)
    if value is not None:
        f["value"] = value
    return {"name": impl, "impl": impl, "negate": negate, "required": required, "fields": f}


def fmt(i, name, *specs):
    return {"id": i, "name": name, "specs": list(specs)}


A = [fmt(1, "Upscaled", spec("ReleaseTitleSpecification", r"\bup[ .]?scal(e|ed)\b")),
     fmt(2, "Remux 2160p", spec("ResolutionSpecification", 2160, required=True), spec("QualityModifierSpecification", 5, required=True)),
     fmt(3, "Not WEB", spec("SourceSpecification", 7, negate=True, required=True)),
     fmt(4, "Flagged", spec("IndexerFlagSpecification", 1, required=True)),
     fmt(5, "DV", spec("ReleaseTitleSpecification", r"\b(dv|dovi|dolby[ .]?vision)\b")),
     fmt(6, "HDR10+", spec("ReleaseTitleSpecification", r"hdr10(\+|plus)", required=True), spec("ReleaseTitleSpecification", r"bad", negate=True)),
     fmt(7, "Group A", spec("ReleaseGroupSpecification", r"^(framestor|ntb)$"), spec("ReleaseGroupSpecification", r"^hone$")),
     fmt(8, "English", spec("LanguageSpecification", 1, required=True)),
     fmt(9, "Not French", spec("LanguageSpecification", 2, negate=True)),
     fmt(10, "Big", spec("SizeSpecification", min=10, max=200)),
     fmt(11, "Bluray 1080", spec("SourceSpecification", 9, required=True), spec("ResolutionSpecification", 1080, required=True)),
     fmt(12, "Web or Rip", spec("SourceSpecification", 7), spec("SourceSpecification", 8)),
     fmt(13, "Bad regex", spec("ReleaseTitleSpecification", r"([unclosed")),
     fmt(14, "Edition", spec("EditionSpecification", r"director'?s?[ .]cut|extended")),
     fmt(15, "Screener", spec("QualityModifierSpecification", 2)),
     fmt(16, "Named", spec("ReleaseTitleSpecification", r"(?<year>\d{4})"))]
B = A + [fmt(20, "Lookbehind", spec("ReleaseTitleSpecification", r"(?<=[. ])x26[45](?=[. -])")),
         fmt(21, "Lookahead", spec("ReleaseTitleSpecification", r"^(?!.*hdtv).*1080p"))]
LANGS = {"1": "English", "2": "French", "3": "German"}


def prof(i, name, scores):
    return {"id": i, "name": name, "min": 0, "cutoff": 100, "scores": {str(k): v for k, v in scores.items()}}


def snap(app, formats, profiles):
    return {"fetched": 0, "formats": formats, "profiles": profiles, "languages": LANGS, "hash": "x", "accuracy": None}


def profs(zero_unknown):
    base = {1: -10000, 2: 500, 3: 10, 5: 400, 6: 300, 7: 100, 9: 5, 10: 20, 11: 50, 12: -5, 14: 30, 15: -300, 16: 1}
    p1 = {**base, 4: 0, 8: 0}                              # indexer flag / language rules carry no points: always decidable
    p2 = {**base, 4: 50, 8: 25}                            # ...they do: undecidable unless flags / languages are given
    p3 = {**base, 13: 7}                                   # an unreadable expression carries points: never decidable
    p4 = {**base, 20: 15, 21: 15}                          # look-around expressions carry points (system B only has them)
    return [prof(7, "NoUnknownPoints", p1), prof(8, "WithUnknownPoints", p2), prof(9, "Empty", {}),
            prof(10, "BadRegexPoints", p3), prof(11, "Lookaround", p4)]


names = json.load(gzip.open(os.path.join(os.path.dirname(__file__), "golden_names.json.gz"), "rt", encoding="utf-8"))
R.shuffle(names)
cases = []
for n in names[:2500]:
    size = R.choice([None, None, 3 * 2**30, 25 * 2**30, 80 * 2**30])
    langs = R.choice([None, None, ["English"], ["French"], ["English", "German"], []])
    flags = R.choice([None, None, 0, 1, 2])
    cases.append({"title": n["title"], "size": size, "languages": langs, "flags": flags, "app": R.choice(["radarr", "sonarr"])})

out = {"cases": cases, "snapshots": {}}
for key, fm in (("A", A), ("B", B)):
    for app in ("radarr", "sonarr"):
        data = {app: snap(app, fm, profs(False))}
        out["snapshots"][f"{key}-{app}"] = data[app]
        res = []
        for c in cases:
            if c["app"] != app:
                res.append(None)
                continue
            row = {}
            for pid in (7, 8, 9, 10, 11, 99):
                r = scoring.local_score(app, pid, c["title"], size=c["size"], languages=c["languages"], flags=c["flags"], data=data)
                row[str(pid)] = None if r is None else {"score": r["score"], "formats": r["formats"]}
            res.append(row)
        out[f"results-{key}-{app}"] = res

# penalties
PEN = []
scores = {"Upscaled": -10000, "Remux Tier 1": 1500, "Mild": -50, "Bad Group": -1000}
for n in names[:1500]:
    v = releases.parse_title(n["title"], None, "eng", None)
    rel = {"title": n["title"], "customFormats": [{"name": x} for x in R.sample(list(scores), R.randint(0, 3))],
           "customFormatScore": R.choice([None, 0, -5000, -999, -1000, 25])}
    if R.random() < .2:
        rel["title"] = rel["title"].replace(".", ".Upscale.", 1) if R.random() < .5 else rel["title"] + ".AI.Upscaled"
    for S in ({"avoid_penalized_video": True, "penalty_block_at": -1000, "avoid_fake_4k": True},
              {"avoid_penalized_video": True, "penalty_block_at": -10000, "avoid_fake_4k": False},
              {"avoid_penalized_video": False, "penalty_block_at": -1000, "avoid_fake_4k": True}):
        v2 = releases.parse_title(rel["title"], None, "eng", None)
        PEN.append({"release": rel, "settings": S, "video": {k: v2["video"][k] for k in ("res", "hdr", "source")},
                    "out": penalties.video_block_reasons(S, rel, v2, scores)})
out["penalties"] = PEN
out["penalty_scores"] = scores
with gzip.open(os.path.join(os.path.dirname(__file__), "golden_scoring.json.gz"), "wt", encoding="utf-8") as f:
    json.dump(out, f)
print(len(cases), "cases,", len(PEN), "penalty cases")
