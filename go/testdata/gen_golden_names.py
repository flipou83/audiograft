"""Writes go/internal/clients/testdata/golden_ratio.json: difflib ratios computed by PYTHON, to check the Go port."""
import difflib, json, os, random, sys
sys.path.insert(0, os.getcwd())
from audiograft import prowlarr
rnd = random.Random(3)
W = ["the", "film", "2013", "1080p", "bluray", "x264", "truehd", "atmos", "7", "1", "remux", "web", "dl", "ddp5", "dts", "hd", "ma", "extended", "cut", "fr", "vff", "multi"]
def name():
    return " ".join(rnd.choice(W) for _ in range(rnd.randint(1, 14)))
out = []
for _ in range(6000):
    a = name()
    b = a if rnd.random() < .2 else (a[:rnd.randint(0, len(a))] + rnd.choice(["", " x", "z"]) + a[rnd.randint(0, len(a)):] if rnd.random() < .5 else name())
    if rnd.random() < .1:
        b = a + rnd.choice([".", " ", " proper"])
    out.append({"a": a, "b": b, "same": prowlarr.same_name(a, b), "na": prowlarr.norm(a)})
out += [{"a": a, "b": b, "same": prowlarr.same_name(a, b), "na": prowlarr.norm(a)} for a, b in
        [("", ""), ("Film.2013.1080p", "film 2013 1080p"), ("Été.Ünïcode", "ete unicode"), ("A", "a"), ("???", "film")]]
json.dump(out, open("go/internal/clients/testdata/golden_ratio.json", "w"))
print(len(out), "pairs;", sum(o["same"] for o in out), "same")
