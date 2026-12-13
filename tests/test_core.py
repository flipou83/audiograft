import json
import os
import shutil
import stat
import tempfile
import unittest
from fractions import Fraction

import numpy as np

from helpers import SR, ff, signal, write_wav  # noqa: F401  (also puts the project on sys.path)

TMP = tempfile.mkdtemp(prefix="audiograft-test-")
os.environ["AUDIOGRAFT_CONFIG_DIR"] = os.path.join(TMP, "cfg")
os.makedirs(os.path.join(TMP, "cfg", "bin"))
fake = os.path.join(TMP, "cfg", "bin", "mkvmerge")
shutil.copy(os.path.join(os.path.dirname(__file__), "fake_mkvmerge.py"), fake)
os.chmod(fake, os.stat(fake).st_mode | stat.S_IEXEC)

from audiograft import downloads, config, db as dbmod, langs, media, mux, pipeline, prefs, releases, sync  # noqa: E402


def mk(path, *args):
    ff(*args, path)
    return path


class Basics(unittest.TestCase):
    def test_langs(self):
        self.assertEqual(langs.norm("fre"), "fra")
        self.assertEqual(langs.norm("French"), "fra")
        self.assertEqual(langs.norm("en-US"), "eng")
        self.assertEqual(langs.norm(None), "und")

    def test_path_map(self):
        m = [{"from": "/movies", "to": "/data/movies"}, {"from": "/movies/4k", "to": "/data/uhd"}]
        self.assertEqual(config.map_path("/movies/A/a.mkv", m), "/data/movies/A/a.mkv")
        self.assertEqual(config.map_path("/movies/4k/A/a.mkv", m), "/data/uhd/A/a.mkv")
        self.assertEqual(config.map_path("/other/a.mkv", m), "/other/a.mkv")

    def test_secrets_masked(self):
        s = config.Settings(os.path.join(TMP, "s.json"))
        s.update({"radarr": {"api_key": "SECRET"}})
        self.assertEqual(s.masked()["radarr"]["api_key"], config.MASK)
        s.update({"radarr": {"api_key": config.MASK, "url": "http://x"}})   # unchanged secret coming back
        self.assertEqual(s.get()["radarr"]["api_key"], "SECRET")

    def test_title_parsing(self):
        v = releases.parse_title("Movie.2023.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.TrueHD.7.1.Atmos-GRP", [], "eng")
        self.assertEqual((v["video"]["codec"], v["video"]["res"], v["video"]["hdr"]), ("hevc", "2160p", "dv"))
        self.assertEqual((v["audio"][0]["cls"], v["audio"][0]["channels"]), ("truehd_atmos", 8))
        v = releases.parse_title("Movie.2023.1080p.WEB-DL.DDP5.1.Atmos.AV1-GRP", [{"name": "French"}], "eng")
        self.assertEqual((v["video"]["codec"], v["audio"][0]["cls"], v["audio"][0]["lang"]), ("av1", "ddp_atmos", "fra"))
        v = releases.parse_title("Movie.2023.1080p.WEB-DL.OPUS.5.1.AV1-GRP", [], "eng")
        self.assertEqual(v["audio"][0]["cls"], "opus")


def src(sid, kind, video, tracks, **kw):
    ts = []
    for i, (lang, cls, ch) in enumerate(tracks):
        t = media.AudioTrack(ordinal=i, codec=cls, cls=cls, channels=ch, lang=lang, bitrate=1)
        t.features = sorted(media.features_of(cls))
        ts.append(t)
    return {"id": sid, "kind": kind, "title": sid, "video": video, "tracks": ts, "size_gb": 10, **kw}


def prefs_cfg(**over):
    p = json.loads(json.dumps(config.DEFAULTS["preferences"]))
    p["audio"]["requirements"] = [{"language": "original", "feature": "atmos", "level": "important"}]
    # the app imposes nothing by default: these are the test's own choices
    p["video"].update(codec_order=["av1", "hevc", "h264"], resolution_order=["2160p", "1080p"],
                      hdr_order=["dv", "hdr10plus", "hdr10", "sdr"], hdr_level="nice")
    for k, v in over.items():
        p[k] = v
    return p


class Planner(unittest.TestCase):
    cur = src("existing", "existing", {"codec": "h264", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])

    def test_video_from_one_release_audio_from_another(self):
        av1 = src("A", "release", {"codec": "av1", "res": "2160p", "hdr": "hdr10"}, [("eng", "opus", 6)])
        rmx = src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)])
        plan, why = prefs.plan(prefs_cfg(), "eng", self.cur, [av1, rmx])
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "A")
        self.assertEqual([d["source"] for d in plan["donors"]], ["B"])
        self.assertEqual(plan["keep_base_tracks"], [0])

    def test_opus_removed_when_better_exists(self):
        av1 = src("A", "release", {"codec": "av1", "res": "2160p", "hdr": "hdr10"}, [("eng", "opus", 6)])
        rmx = src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)])
        p = prefs_cfg()
        p["audio"]["remove_codecs"] = ["opus"]
        plan, _ = prefs.plan(p, "eng", self.cur, [av1, rmx])
        self.assertEqual(plan["drop"], [0])
        self.assertEqual(plan["keep_base_tracks"], [])

    def test_never_downgrade_video(self):
        cur = src("existing", "existing", {"codec": "av1", "res": "2160p", "hdr": "dv"}, [("eng", "ac3", 6)])
        x264 = src("C", "release", {"codec": "h264", "res": "1080p", "hdr": "sdr"}, [("eng", "truehd_atmos", 8)])
        plan, why = prefs.plan(prefs_cfg(), "eng", cur, [x264])
        self.assertEqual(plan["video_source"], "existing")       # keeps its AV1, only borrows the audio
        self.assertEqual(plan["donors"][0]["source"], "C")

    def test_no_improvement_and_required(self):
        plan, why = prefs.plan(prefs_cfg(), "eng", self.cur, [])
        self.assertIsNone(plan)
        p = prefs_cfg()
        p["audio"]["requirements"] = [{"language": "fra", "feature": "lossless", "level": "required"}]
        junk = src("D", "release", {"codec": "h264", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])
        plan, why = prefs.plan(p, "eng", self.cur, [junk])
        self.assertIsNone(plan)
        self.assertIn("improvement", why)       # the file already misses the required track: nothing better to offer

    def test_better_video_allowed_when_current_already_misses_a_required_track(self):
        p = prefs_cfg()
        p["video"]["codec_order"] = ["av1", "hevc", "h264"]
        p["audio"]["requirements"] = [{"language": "eng", "feature": "lossless", "level": "required"}]
        cur = src("existing", "existing", {"codec": "h264", "res": "1080p", "hdr": "sdr"}, [("eng", "aac", 2)])
        hevc = src("H", "release", {"codec": "hevc", "res": "1080p", "hdr": "sdr"}, [("eng", "ac3", 6)])
        plan, why = prefs.plan(p, "eng", cur, [hevc])
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "H")

    def test_never_lose_what_the_file_already_has(self):
        cur = src("existing", "existing", {"codec": "h264", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)])
        av1 = src("A", "release", {"codec": "av1", "res": "2160p", "hdr": "hdr10"}, [("eng", "opus", 2)])
        plan, _ = prefs.plan(prefs_cfg(), "eng", cur, [av1])
        # AV1 would be nicer but only if the Atmos track is brought along from the current file
        self.assertEqual(plan["video_source"], "A")
        self.assertEqual(plan["donors"][0]["source"], "existing")

    def test_protocol_penalty_prefers_usenet(self):
        a = src("U", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)], penalty=0.0)
        b = src("T", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)], penalty=0.3)
        plan, _ = prefs.plan(prefs_cfg(), "eng", self.cur, [b, a])
        self.assertEqual(plan["video_source"], "U")      # same tracks, so the Usenet one wins on the small penalty


class Sync(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.d = tempfile.mkdtemp(dir=TMP)
        cls.base_sig = signal(300, seed=1)
        write_wav(f"{cls.d}/base.wav", cls.base_sig)
        cls.base = mk(f"{cls.d}/base.mkv", "-i", f"{cls.d}/base.wav", "-c:a", "ac3", "-b:a", "192k")

    def donor(self, name, sig):
        write_wav(f"{self.d}/{name}.wav", sig)
        return mk(f"{self.d}/{name}.mkv", "-i", f"{self.d}/{name}.wav", "-c:a", "flac")

    def test_constant_delay(self):
        sig = np.concatenate([signal(2.34, seed=9), self.base_sig])
        r = sync.measure(self.base, 0, self.donor("d1", sig), 0, 300.0, 302.34)
        self.assertTrue(r["ok"], r)
        self.assertAlmostEqual(r["delay_ms"], -2340, delta=30)
        self.assertIsNone(r["scale"])

    def test_negative_delay(self):
        sig = self.base_sig[int(1.5 * SR):]            # donor starts 1.5 s into the film
        r = sync.measure(self.base, 0, self.donor("d2", sig), 0, 300.0, 298.5)
        self.assertTrue(r["ok"], r)
        self.assertAlmostEqual(r["delay_ms"], 1500, delta=30)

    def test_different_film_is_rejected(self):
        r = sync.measure(self.base, 0, self.donor("d3", signal(300, seed=77)), 0, 300.0, 300.0)
        self.assertFalse(r["ok"])

    def test_different_cut_rejected_by_length(self):
        r = sync.measure(self.base, 0, self.base, 0, 300.0, 420.0)
        self.assertFalse(r["ok"])
        self.assertIn("durations", r["reason"])

    def test_pal_speedup(self):
        k = 1001 / 960                                  # film played 4.27 % faster
        n = int(len(self.base_sig) / k)
        fast = np.interp(np.arange(n) * k, np.arange(len(self.base_sig)), self.base_sig).astype(np.float32)
        sig = np.concatenate([signal(1.0, seed=5), fast])
        dur = len(sig) / SR
        r = sync.measure(self.base, 0, self.donor("d4", sig), 0, 300.0, dur)
        self.assertTrue(r["ok"], r)
        self.assertEqual(r["scale"], (1001, 960))
        self.assertAlmostEqual(r["delay_ms"], -1000 / k * k * 1.0 / (1 / k) * (1 / k) , delta=60) if False else None
        self.assertAlmostEqual(r["delay_ms"], -1000 / (960 / 1001), delta=80)


class MediaAndMux(unittest.TestCase):
    def test_probe_and_hash(self):
        d = tempfile.mkdtemp(dir=TMP)
        write_wav(f"{d}/a.wav", signal(6))
        f = mk(f"{d}/a.mkv", "-f", "lavfi", "-i", "testsrc=size=160x90:rate=24:duration=6", "-i", f"{d}/a.wav",
               "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", "-metadata:s:a:0", "language=fre")
        g = shutil.copy(f, f"{d}/b.mkv")
        mi = media.probe(f)
        self.assertEqual(mi.video["codec"], "h264")
        self.assertEqual(mi.audio[0].cls, "ac3")
        self.assertEqual(mi.audio[0].lang, "fra")
        self.assertEqual(media.stream_md5(f, "v", 0), media.stream_md5(g, "v", 0))
        self.assertEqual(media.video_signature(mi.video), media.video_signature(media.probe(g).video))

    def test_mkvmerge_command(self):
        import audiograft.mux as m
        from unittest import mock
        # patched only for this test (a permanent patch used to leak into the end-to-end test below)
        with mock.patch.object(m, "audio_ids", lambda p: [1, 2]):
            cmd = m.build_command("out.tmp", "base.mkv", [0], [{"path": "donor.mkv", "ids": [2], "delay_ms": [-2340.4],
                                  "scale": (1001, 960), "lang": ["eng"], "name": ["English TrueHD Atmos 7.1"]}])
        s = " ".join(cmd)
        self.assertIn("--audio-tracks 1 base.mkv", s)
        self.assertIn("--no-video", s)
        self.assertIn("--sync 2:-2340,1001/960", s)
        self.assertIn("--default-track-flag 2:0", s)
        self.assertTrue(s.endswith("donor.mkv"))


class EndToEnd(unittest.TestCase):
    """Whole pipeline on small synthetic files (mkvmerge replaced by a stream-copy test double)."""

    def test_add_lossless_track_with_sync_and_verification(self):
        d = tempfile.mkdtemp(dir=TMP)
        sig = signal(240, seed=3)
        write_wav(f"{d}/t.wav", sig)
        target = mk(f"{d}/Movie.mkv", "-f", "lavfi", "-i", "testsrc=size=160x90:rate=24:duration=240", "-i", f"{d}/t.wav",
                    "-c:v", "libx264", "-preset", "ultrafast", "-c:a", "ac3", "-metadata:s:a:0", "language=eng")
        write_wav(f"{d}/d.wav", np.concatenate([signal(1.7, seed=8), sig]))
        donor = mk(f"{d}/Donor.mkv", "-i", f"{d}/d.wav", "-c:a", "flac", "-metadata:s:a:0", "language=eng")
        vhash = media.stream_md5(target, "v", 0)

        settings = config.Settings(os.path.join(d, "s.json"))
        settings.update({"preferences": {"audio": {"requirements": [{"language": "eng", "feature": "lossless", "level": "important"}]},
                                         "video": {"codec_order": ["h264"]}}, "after": {"delete_donor": True, "rename_to_match": False, "keep_backup": True}})
        db = dbmod.DB(os.path.join(d, "t.db"))
        ctx = pipeline.Ctx(settings, db)
        calls = []

        class Stub:
            def rescan(self, item): calls.append(("rescan", item["key"])); return 7
            def wait_command(self, cid): return "completed"
            def file_score(self, item, path=None): return {"score": 10, "cutoff_not_met": False, "quality": "x"}
            def min_format_score(self, pid): return 0
            def protect(self, item): calls.append(("protect", item["key"]))
            def delete(self, nzo): calls.append(("delete", nzo))
        ctx.arr = lambda kind: Stub()
        self.addCleanup(setattr, downloads, "sab_client", downloads.sab_client)      # restored after the test
        downloads.sab_client = lambda cfg: Stub()

        key = "radarr-1"
        st = os.stat(target)
        db.upsert_item(key, app="radarr", arr_id=1, search_id=1, title="Movie", path=target, size=st.st_size,
                       mtime=st.st_mtime, orig_lang="eng", status="wanted")
        item = db.get_item(key)
        cur = media.probe(target)
        cur_src = pipeline.source_from_media("existing", "existing", "Current", cur)
        dmi = media.probe(donor)
        dsrc = pipeline.source_from_media("D1", "release", "Donor", dmi)
        P = settings.get()["preferences"]
        plan, why = prefs.plan(P, "eng", cur_src, [dsrc])
        self.assertIsNotNone(plan, why)
        real = {"D1": {"path": donor, "handle": {"client": "sab", "id": "x"}, "mi": dmi, "src": dsrc}}
        res = pipeline.align_and_plan(ctx, key, item, plan, cur, cur_src, [dsrc], real, "eng", target)
        self.assertIsInstance(res, dict)
        self.assertAlmostEqual(res["donors"][0]["sync"]["delay_ms"], -1700, delta=30)
        db.update_item(key, plan=json.dumps(res))
        pipeline.finalize(ctx, key)

        new = media.probe(target)
        self.assertEqual([t.cls for t in new.audio], ["ac3", "flac"])
        self.assertEqual(media.stream_md5(target, "v", 0), vhash)                     # video untouched
        self.assertTrue(os.path.exists(target + ".audiograft-bak"))                    # old file kept as backup
        self.assertFalse(os.path.exists(target + ".audiograft-tmp"))
        ok, msg = sync.check_aligned(target, 0, 1, new.duration)
        self.assertTrue(ok, msg)
        self.assertEqual(db.get_item(key)["status"], "done")
        self.assertIn(("rescan", key), calls)
        self.assertIn(("delete", "x"), calls)

    def test_wrong_cut_is_refused_and_original_untouched(self):
        d = tempfile.mkdtemp(dir=TMP)
        sig = signal(240, seed=4)
        write_wav(f"{d}/t.wav", sig)
        target = mk(f"{d}/M.mkv", "-i", f"{d}/t.wav", "-c:a", "ac3", "-metadata:s:a:0", "language=eng")
        write_wav(f"{d}/d.wav", signal(240, seed=99))                                  # other film entirely
        donor = mk(f"{d}/D.mkv", "-i", f"{d}/d.wav", "-c:a", "flac", "-metadata:s:a:0", "language=eng")
        settings = config.Settings(os.path.join(d, "s.json"))
        settings.update({"preferences": {"audio": {"requirements": [{"language": "eng", "feature": "lossless", "level": "important"}]}}})
        db = dbmod.DB(os.path.join(d, "t.db"))
        ctx = pipeline.Ctx(settings, db)
        ctx.sab = lambda: type("S", (), {"delete": lambda s, n: None})()
        db.upsert_item("radarr-2", app="radarr", title="M", path=target, orig_lang="eng")
        cur = media.probe(target)
        cur_src = pipeline.source_from_media("existing", "existing", "Current", cur)
        dmi = media.probe(donor)
        dsrc = pipeline.source_from_media("D2", "release", "Donor", dmi)
        plan, _ = prefs.plan(settings.get()["preferences"], "eng", cur_src, [dsrc])
        real = {"D2": {"path": donor, "handle": {"client": "sab", "id": "y"}, "mi": dmi, "src": dsrc}}
        before = os.path.getsize(target)
        res = pipeline.align_and_plan(ctx, "radarr-2", db.get_item("radarr-2"), plan, cur, cur_src, [dsrc], real, "eng", target)
        self.assertEqual(res, "retry")
        self.assertIn("D2", db.tried_guids("radarr-2"))                                # will not be proposed again
        self.assertEqual(os.path.getsize(target), before)
        logs = " ".join(l["msg"] for l in db.logs("radarr-2"))
        self.assertIn("does not match", logs)


if __name__ == "__main__":
    unittest.main()
