"""Reference answers of sync.ncc_peak / check_times / candidate_ratios (numpy) for the Go port. Run from the repository root."""
import base64, gzip, json, sys
import numpy as np
sys.path.insert(0, ".")
from audiograft import sync
rng = np.random.default_rng(11)
cases = []
for i in range(6):
    n, m = 8000 * 6 + i * 977, 8000 * 20 + i * 3001
    sig = (rng.standard_normal(m) * (0.3 + 0.1 * i)).astype(np.float32)
    sig += (np.sin(np.arange(m) / (30 + i)) * 0.4).astype(np.float32)
    off = int(rng.integers(0, m - n))
    ref = sig[off:off + n].copy()
    if i % 3 == 1:
        ref += (rng.standard_normal(n) * 0.8).astype(np.float32)       # noisy
    if i == 5:
        ref = (rng.standard_normal(n)).astype(np.float32)               # no match at all
    lag, conf = sync.ncc_peak(ref, sig)
    cases.append({"ref": base64.b64encode(ref.tobytes()).decode(), "sig": base64.b64encode(sig.tobytes()).decode(),
                  "lag": int(lag), "conf": float(conf), "off": off})
times = []
for base in (600.0, 3600.0, 7300.0, 9000.5):
    for win in (40.0,):
        for every in (0, 300, 120, 60, 600):
            times.append({"base": base, "win": win, "every": every, "times": sync.check_times(base, win, every)})
ratios = []
rng2 = np.random.default_rng(3)
for _ in range(400):
    b = float(rng2.choice([5400.0, 7200.5, 100.0, 0.0, 6000.0]))
    k = float(rng2.choice([1, 1.001, 0.999, 25 / 24, 24 / 25, 1.04, 1.0005, 1.0001, 1.0416, 1.3]))
    d = b * k + float(rng2.choice([0, 0, 30, -20, 90]))
    ratios.append({"base": b, "donor": d, "ratios": [str(r) for r in sync.candidate_ratios(b, d)]})
json.dump({"ncc": cases, "times": times, "ratios": ratios}, gzip.open("go/internal/engine/testdata/golden_sync.json.gz", "wt"))
print(len(cases), len(times), len(ratios))
