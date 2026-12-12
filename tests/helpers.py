import os
import subprocess
import sys

import numpy as np
from scipy.io import wavfile

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
SR = 16000


def signal(seconds, seed=1):
    """Speech-like test sound: noise with a slowly changing loudness."""
    rng = np.random.default_rng(seed)
    n = int(seconds * SR)
    env = np.interp(np.arange(n), np.arange(0, n + SR, SR // 4)[: n // (SR // 4) + 2],
                    rng.random(n // (SR // 4) + 2) + 0.15)
    return (rng.standard_normal(n) * env * 0.25).astype(np.float32)


def write_wav(path, x):
    wavfile.write(path, SR, (np.clip(x, -1, 1) * 32000).astype(np.int16))


def ff(*args):
    r = subprocess.run(["ffmpeg", "-v", "error", "-y", "-nostdin", *args], capture_output=True, text=True)
    assert r.returncode == 0, r.stderr
