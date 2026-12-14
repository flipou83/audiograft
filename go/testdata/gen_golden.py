"""Writes golden_names.json.gz: what the PYTHON Audiograft answers for a large, reproducible set of release names.
The Go tests must give the same answers. Run from the repository root:  python3 go/testdata/gen_golden.py"""
import json, os, random, sys
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", ".."))
os.environ.setdefault("AUDIOGRAFT_CONFIG_DIR", "/tmp/audiograft-golden")
from audiograft import releases, titles, media

R = random.Random(20261214)
BASES = ["The.Movie.Name.2013", "Some Film (2020)", "Show.Name.S02E05", "Another_Title_1999", "Les.Misérables.2012", "Film.2160p.Edition.2021",
         "A.1917.Story.2019", "Movie.Part.2.2005", "Show.S10E100.Title", "Mr.Robot.S01E01"]
SEP = [".", " ", "_", "."]
RES = ["2160p", "1080p", "720p", "1080i", "4K", "UHD", "480p", ""]
SRC = ["BluRay", "Blu-ray", "REMUX", "BluRay.REMUX", "WEB-DL", "WEBRip", "AMZN.WEB-DL", "NF.WEB-DL", "HDTV", "DVDRip", "BDRip", ""]
HDR = ["HDR", "HDR10", "HDR10+", "HDR10Plus", "DV", "DoVi", "Dolby.Vision", "DV.HDR10+", "DV.HDR", "", ""]
COD = ["x264", "x265", "H.264", "H 265", "HEVC", "AVC", "AV1", "VC-1", "", "H264"]
AUD = ["TrueHD.Atmos.7.1", "TrueHD.7.1", "TrueHD 5.1", "DTS-HD.MA.5.1", "DTS-HD MA 7.1", "DTS-X", "DTS:X.7.1", "DTS.5.1", "DTS", "DD+.5.1",
       "DDP5.1", "DDP.Atmos.5.1", "EAC3.5.1", "E-AC-3", "DD5.1", "DD.5.1", "AC3", "AAC.2.0", "AAC", "FLAC.2.0", "Opus", "Atmos", "DD+.Atmos", "",
       "DTS-HD.HRA", "LPCM.2.0", "DTS-ES.6.1", "MP3", "Dolby.Digital", "DD.Plus.7.1"]
GRP = ["-GROUP", "-FraMeSToR", "-NTb", "-dl", "-RGB[rarbg]", "", "-x", "-WEB", "-HONE[TGx]"]
EXT = ["", ".mkv", ".mp4"]
MISC = ["MULTi", "Dual", "VFF", "TRUEFRENCH", "Extended", "Directors.Cut", "REPACK", "PROPER", "iNTERNAL", "[]", "()", ""]
CF = ["Remux Tier 1", "DV HDR10", "Atmos", "", "x265 (HD)"]
CLS = ["truehd_atmos", "truehd", "dtshd_ma", "dts_x", "ddp_atmos", "ddp", "ac3", "dts", "aac", "flac", "opus", "pcm", "mp3", "dtshd_hra"]


def name():
    s = R.choice(SEP)
    parts = [R.choice(BASES).replace(".", s) if s != "." else R.choice(BASES), R.choice(MISC), R.choice(RES), R.choice(SRC), R.choice(HDR),
             R.choice(COD) if R.random() < .8 else "", R.choice(AUD) if R.random() < .85 else ""]
    R.shuffle(parts[1:4]) if R.random() < .3 else None
    n = s.join(p for p in parts if p)
    return n + R.choice(GRP) + R.choice(EXT)


out = []
for _ in range(5000):
    t = name()
    langs = R.choice([None, [], ["English"], [{"name": "French"}], ["Unknown", "German"], ["French", "English"]])
    orig = R.choice(["eng", "fra", "und", "jpn"])
    cf = R.choice([None, [], R.sample(CF, 2)])
    v = releases.parse_title(t, langs, orig, cf)
    comp = []
    for _ in range(3):
        tr = [{"cls": R.choice(CLS), "channels": R.choice([0, 1, 2, 6, 8, 3]), "bitrate": R.choice([0, 640000, 1500000, 4000000])}
              for _ in range(R.randint(0, 5))]
        k = R.choice([1, 2, 3])
        comp.append({"tracks": tr, "kinds": k, "title": titles.compose_title(t, tr, k)})
    out.append({"title": t, "languages": langs, "original": orig, "cf": cf,
                "view": {"video": {k: v["video"][k] for k in ("codec", "res", "hdr")},
                         "audio": [{k: a[k] for k in ("cls", "channels", "lang", "confirmed", "features")} for a in v["audio"]], "multi": v["multi"]},
                "remux": releases.is_remux(t), "edition": media.edition_of(t), "compose": comp})
import gzip
with gzip.open(os.path.join(os.path.dirname(__file__), "golden_names.json.gz"), "wt", encoding="utf-8") as f:
    json.dump(out, f, ensure_ascii=False)
print(len(out), "names written")
