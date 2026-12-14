"""Writes go/internal/mux/testdata/golden_mux.json: mkvmerge command lines built by the PYTHON code, with a fake mkvmerge.
Run from the repository root:  python3 go/testdata/gen_golden_mux.py"""
import json, os, random, sys
sys.path.insert(0, os.getcwd())
os.environ["PATH"] = os.path.abspath("go/internal/mux/testdata/bin") + os.pathsep + os.environ["PATH"]
from audiograft import mux, tools  # noqa: E402

tools.bin_dir = lambda: "/nonexistent"
rnd = random.Random(7)
cases = []
for n in range(600):
    base = rnd.choice(["/m/base film.mkv", "/m/base.mkv"])
    keep_all = rnd.random() < .3
    keep = None if keep_all else sorted(rnd.sample(range(3), rnd.randint(0, 3)))
    donors = []
    for i in range(rnd.randint(0, 3)):
        k = rnd.randint(1, 2)
        ids = rnd.sample([1, 2], k)
        d = {"path": f"/dl/donor{i}.mkv", "ids": ids, "delay_ms": [rnd.choice([0, -42.5, 41.5, 0.5, 1.5, 333.3, -120.49]) for _ in ids]}
        if rnd.random() < .4:
            d["scale"] = rnd.choice([(24000, 25025), (25025, 24000)])
        if rnd.random() < .6:
            d["lang"] = [rnd.choice(["eng", "fre", "und", ""]) for _ in ids]
        if rnd.random() < .5:
            d["name"] = [rnd.choice(["", "English TrueHD Atmos 7.1", "Français DD+ 5.1"]) for _ in ids]
        donors.append(d)
    order = None
    if rnd.random() < .6:
        order = [(rnd.choice([0] + list(range(1, len(donors) + 1))), rnd.randint(1, 3)) for _ in range(rnd.randint(1, 4))]
    names = None
    if rnd.random() < .5:
        names = {o: rnd.choice(["", "English DD 5.1", "Anglais"]) for o in rnd.sample(range(4), rnd.randint(1, 3))}
    cmd = mux.build_command("/out/final.mkv", base, keep, donors, order=order, base_names=names)
    cases.append({"spec": {"out": "/out/final.mkv", "base": base, "keep": keep, "keep_all": keep is None, "donors": donors, "order": order, "names": names},
                  "cmd": cmd})
json.dump(cases, open("go/internal/mux/testdata/golden_mux.json", "w"))
print(len(cases), "cases; sample:", " ".join(cases[3]["cmd"])[:200])
