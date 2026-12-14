"""Find out how an audio track from another release must be shifted (and, for PAL-speedup style differences,
stretched) so it lines up with the base file. Pure listening: cross-correlation of the sound at several points.
Nothing here modifies any file."""
import subprocess
from fractions import Fraction

import numpy as np

from . import tools

SR = 8000
# donor_duration / base_duration ratios we know how to fix with a timestamp scale (no re-encode)
KNOWN_RATIOS = [Fraction(1, 1), Fraction(1001, 1000), Fraction(1000, 1001), Fraction(25, 24), Fraction(24, 25),
                Fraction(1001, 960), Fraction(960, 1001)]
FRACTIONS = [0.08, 0.2, 0.32, 0.44, 0.56, 0.68, 0.8, 0.9]


MAX_POINTS = 30


def check_times(base_dur, win, every_s=0.0):
    """Start times (seconds) of the sound windows that are compared. every_s = 0: the 8 fixed spots (8 % ... 90 % of the film).
    Otherwise one window every `every_s` seconds from the beginning (4 %) to the end (96 %), at most MAX_POINTS."""
    if not every_s or every_s <= 0:
        return [f * base_dur - win / 2 for f in FRACTIONS]
    centers = [0.04 * base_dur]
    c = every_s
    while c < 0.96 * base_dur:
        centers.append(c)
        c += every_s
    centers.append(0.96 * base_dur)
    if len(centers) < len(FRACTIONS):                                # a short film: the 8 fixed spots give more points
        return [f * base_dur - win / 2 for f in FRACTIONS]
    if len(centers) > MAX_POINTS:                                    # a very long film: spread the points evenly
        centers = [centers[round(i * (len(centers) - 1) / (MAX_POINTS - 1))] for i in range(MAX_POINTS)]
    return [x - win / 2 for x in centers]


def decode(path, ordinal, start, dur):
    """Mono 8 kHz float samples of one window of one audio track."""
    start = max(0.0, start)
    cmd = [tools.exe("ffmpeg"), "-v", "error", "-nostdin", "-ss", f"{start:.3f}", "-t", f"{dur:.3f}", "-i", path,
           "-map", f"0:a:{ordinal}", "-vn", "-ac", "1", "-ar", str(SR), "-f", "f32le", "-"]
    p = subprocess.run(cmd, capture_output=True, timeout=300)
    return np.frombuffer(p.stdout, dtype=np.float32).copy()


def ncc_peak(ref, sig):
    """Where does `ref` (short) best match inside `sig` (longer)? -> (lag_samples, confidence 0..1)."""
    n, m = len(ref), len(sig)
    if n < SR * 5 or m < n:
        return 0, 0.0
    ref = ref - ref.mean()
    sig = sig - sig.mean()
    size = 1 << (m + n).bit_length()
    corr = np.fft.irfft(np.fft.rfft(sig, size) * np.conj(np.fft.rfft(ref, size)), size)[: m - n + 1]
    c = np.concatenate([[0.0], np.cumsum(sig.astype(np.float64) ** 2)])
    energy = c[n:] - c[:-n]
    denom = np.sqrt(np.maximum(energy, 1e-9)) * np.sqrt(max(float((ref.astype(np.float64) ** 2).sum()), 1e-9))
    ncc = corr / denom
    k = int(np.argmax(ncc))
    peak = float(ncc[k])
    guard = int(0.2 * SR)
    mask = np.ones_like(ncc, dtype=bool)
    mask[max(0, k - guard): k + guard] = False
    other = float(np.max(np.abs(ncc[mask]))) if mask.any() else 0.0
    if peak < 0.15 or peak < 1.6 * other:      # not a clear, unique match
        return k, 0.0
    return k, peak


def candidate_ratios(base_dur, donor_dur):
    """Speed ratios (donor/base) that could explain the two durations, most likely first.
    Ratio 1 (same speed, maybe different logos) is always tried last as a fallback when the lengths are close."""
    if not base_dur or not donor_dur:
        return []
    r = donor_dur / base_dur
    near = sorted((k for k in KNOWN_RATIOS if k != 1 and abs(r - float(k)) < 0.006), key=lambda k: abs(r - float(k)))
    if abs(r - 1) < 0.0004 or abs(donor_dur - base_dur) <= 60:
        near = near + [Fraction(1, 1)] if abs(r - 1) >= 0.0004 else [Fraction(1, 1)] + near
    return near[:3]


def measure(base_path, base_ord, donor_path, donor_ord, base_dur, donor_dur, max_shift=60.0, win=40.0,
            tol_ms=60.0, ratio=None, progress=None, every_s=0.0):
    """Returns a dict: ok, reason, delay_ms, scale (num, den) or None, points[], confidence."""
    cands = [ratio] if ratio is not None else candidate_ratios(base_dur, donor_dur)
    if not cands:
        return {"ok": False, "reason": f"durations too different ({base_dur:.0f}s vs {donor_dur:.0f}s): another cut?"}
    res = None
    for k in cands:
        res = _measure_with(k, base_path, base_ord, donor_path, donor_ord, base_dur, max_shift, win, tol_ms, progress, every_s)
        if res["ok"]:
            return res
    return res


def _measure_with(k, base_path, base_ord, donor_path, donor_ord, base_dur, max_shift, win, tol_ms, progress, every_s=0.0):
    slope = float(k) - 1.0
    points, prev = [], None
    times = check_times(base_dur, win, every_s)
    cap = 6 if not every_s else MAX_POINTS
    for i, t in enumerate(times):
        if t < 0 or t + win > base_dur:
            continue
        ref = decode(base_path, base_ord, t, win)
        if prev is None:
            expected, margin = t, max_shift
        else:
            expected, margin = prev[1] + (t - prev[0]) * (1 + slope), 6.0
        kf = float(k)
        s0 = max(0.0, expected - margin * kf)
        raw = decode(donor_path, donor_ord, s0, (win + 2 * margin) * kf)
        if k != 1 and len(raw) > 2:              # bring the donor onto the base's time scale before comparing
            raw = np.interp(np.arange(0, len(raw) - 1, kf), np.arange(len(raw)), raw).astype(np.float32)
        sig = raw
        lag, conf = ncc_peak(ref, sig)
        if progress:
            progress((i + 1) / len(times) * 100)
        if conf <= 0:
            continue
        donor_t = s0 + lag * kf / SR                 # time in donor where base time t is found
        points.append({"t": round(t, 1), "offset": donor_t - t, "conf": round(conf, 2)})
        prev = (t, donor_t)
        if len(points) >= cap:
            break
    if len(points) < 3:
        return {"ok": False, "reason": f"could not align the sound (only {len(points)} reliable points)",
                "points": points}
    # donor_time = base_time * k + a  ->  a = donor_t - k*t
    avals = [(p["t"] + p["offset"]) - float(k) * p["t"] for p in points]
    a = float(np.median(avals))
    resid = [abs(v - a) * 1000 for v in avals]
    if max(resid) > tol_ms:
        return {"ok": False, "reason": f"sound drifts by up to {max(resid):.0f} ms: different cut or speed",
                "points": points}
    # to map donor timestamps onto the base timeline: base_time = (donor_time - a) / k
    scale = None if k == 1 else (k.denominator, k.numerator)
    delay_ms = -a / float(k) * 1000.0
    return {"ok": True, "reason": "ok", "delay_ms": round(delay_ms, 1), "scale": scale, "ratio": str(k),
            "points": points, "max_resid_ms": round(max(resid), 1),
            "confidence": round(float(np.mean([p["conf"] for p in points])), 2)}


def check_aligned(path, base_ord, new_ord, dur, tol_ms=60.0, max_shift=3.0, every_s=0.0):
    """After muxing: the added track must now sit at offset ~0 against the base's own track (same file)."""
    r = measure(path, base_ord, path, new_ord, dur, dur, max_shift=max_shift, tol_ms=tol_ms, ratio=Fraction(1, 1), every_s=every_s)
    if not r["ok"]:
        return False, r["reason"]
    worst = max(abs(p["offset"]) for p in r["points"]) * 1000
    if worst > tol_ms:
        return False, f"added track is {worst:.0f} ms out of sync"
    return True, f"aligned within {worst:.0f} ms"
