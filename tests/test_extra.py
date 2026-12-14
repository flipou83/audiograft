"""Tests for: bitrate window, protocol choice (Usenet vs torrent), SABnzbd client, exact 'full download' analysis,
and a smoke test of the web API."""
import json
import os
import sys
import tempfile
import unittest

from helpers import ff, signal, write_wav  # noqa: F401  (puts the project on sys.path)

from audiograft import config, db as dbmod, downloads, media, pipeline, prefs, sab  # noqa: E402

TMP = tempfile.mkdtemp()


def cfg_with(**video):
    p = json.loads(json.dumps(config.DEFAULTS["preferences"]))
    p["audio"]["requirements"] = []
    p["video"].update(video)
    return p


def src(i, kbps, kind="release"):
    return {"id": i, "kind": kind, "title": i, "size_gb": 10, "tracks": [],
            "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10", "kbps": kbps}}


class BitrateWindow(unittest.TestCase):
    def test_in_window_scores_higher(self):
        p = cfg_with(min_kbps=8000, max_kbps=15000, kbps_level="important")
        ok_in = prefs.score(p, "eng", src("a", 12000)["video"], [], strict=True)
        ok_out = prefs.score(p, "eng", src("b", 30000)["video"], [], strict=True)
        self.assertGreater(ok_in[1], ok_out[1])

    def test_required_window_excludes_outside(self):
        p = cfg_with(min_kbps=8000, max_kbps=15000, kbps_level="required")
        valid, _, why = prefs.score(p, "eng", src("b", 30000)["video"], [], strict=True)
        self.assertFalse(valid)
        self.assertTrue(why)
        # 'best available' mode relaxes it
        valid, _, _ = prefs.score(p, "eng", src("b", 30000)["video"], [], strict=False)
        self.assertTrue(valid)

    def test_planner_picks_the_version_inside_the_window(self):
        p = cfg_with(min_kbps=8000, max_kbps=15000, kbps_level="important")
        cur = {"id": "existing", "kind": "existing", "title": "cur", "size_gb": 5, "tracks": [],
               "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10", "kbps": 30000}}
        plan, why = prefs.plan({"video": p["video"], "audio": {"requirements": [], "remove_codecs": []},
                                "fallback": "keep_current"}, "eng", cur, [src("big", 40000), src("fit", 12000)])
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "fit")


class BitrateRanking(unittest.TestCase):
    def mk(self, sid, bitrate):
        t = media.AudioTrack(ordinal=0, codec="truehd", cls="truehd_atmos", channels=8, lang="eng", bitrate=bitrate)
        t.features = sorted(media.features_of("truehd_atmos"))
        return {"id": sid, "kind": "release", "title": sid, "size_gb": 10, "tracks": [t], "cached": True,
                "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10", "kbps": 20000}}

    def test_highest_bitrate_atmos_wins(self):
        p = cfg_with()
        p["audio"]["requirements"] = [{"language": "original", "feature": "truehd_atmos", "level": "important"}]
        p["fallback"] = "keep_current"
        cur = {"id": "existing", "kind": "existing", "title": "cur", "size_gb": 5, "tracks": [],
               "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10", "kbps": 20000}}
        plan, why = prefs.plan(p, "eng", cur, [self.mk("low", 3_000_000), self.mk("high", 5_200_000), self.mk("mid", 4_000_000)])
        self.assertIsNotNone(plan, why)
        used = {k for k in (plan.get("video_source"), *[d for d in plan.get("audio_sources", [])]) if k}
        self.assertIn("high", json.dumps(plan))
        self.assertNotIn("low", json.dumps(plan))


class NoImposedChoices(unittest.TestCase):
    def test_defaults_are_empty(self):
        P = config.DEFAULTS["preferences"]
        for k in ("codec_order", "codec_ban", "resolution_order", "resolution_ban", "hdr_order", "hdr_ban"):
            self.assertEqual(P["video"][k], [])
        self.assertEqual((P["video"]["min_mbps"], P["video"]["max_mbps"], P["video"]["max_gb"]), (0, 0, 0))
        self.assertEqual(P["audio"]["requirements"], [])

    def test_empty_menu_changes_nothing(self):
        p = cfg_with()
        cur = {"id": "existing", "kind": "existing", "title": "c", "size_gb": 5, "tracks": [],
               "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}}
        plan, why = prefs.plan(p, "eng", cur, [src("a", 20000)])
        self.assertIsNone(plan)

    def test_banned_codec_and_hdr(self):
        p = cfg_with(codec_ban=["av1"], hdr_ban=["hdr10plus"])
        self.assertFalse(prefs.score(p, "eng", {"codec": "av1", "res": "1080p", "hdr": "sdr"}, [], strict=False)[0])
        # Dolby Vision file that also carries HDR10+ is banned too
        self.assertFalse(prefs.score(p, "eng", {"codec": "hevc", "res": "1080p", "hdr": "dv", "hdr10plus": True}, [], strict=False)[0])
        self.assertTrue(prefs.score(p, "eng", {"codec": "hevc", "res": "1080p", "hdr": "dv"}, [], strict=False)[0])

    def test_banned_current_file_is_replaced_by_allowed_one(self):
        p = cfg_with(codec_ban=["av1"])
        p["fallback"] = "keep_current"
        cur = {"id": "existing", "kind": "existing", "title": "c", "size_gb": 5, "tracks": [],
               "video": {"codec": "av1", "res": "2160p", "hdr": "hdr10"}}
        ok = {"id": "h", "kind": "release", "title": "h", "size_gb": 5, "tracks": [],
              "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}}
        bad = dict(ok, id="a", video={"codec": "av1", "res": "2160p", "hdr": "hdr10"})
        plan, why = prefs.plan(p, "eng", cur, [bad, ok])
        self.assertEqual(plan["video_source"], "h")

    def test_mbps_window_wins_over_arr_value(self):
        self.assertEqual(prefs.window({"min_mbps": 8, "max_mbps": 15, "max_kbps": 99999}), (8000, 15000))
        self.assertEqual(prefs.window({"max_kbps": 30000}), (0, 30000))

    def _trk(self, i, lang):
        t = media.AudioTrack(ordinal=i, codec="ac3", cls="ac3", channels=6, lang=lang, bitrate=448000)
        t.features = sorted(media.features_of("ac3"))
        return t

    def _lang_plan(self, orig, keep_orig=True):
        cur = {"id": "existing", "kind": "existing", "title": "c", "size_gb": 5, "tracks": [self._trk(0, "eng")],
               "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}}
        better = {"id": "b", "kind": "release", "title": "b", "size_gb": 5,
                  "tracks": [self._trk(0, "eng"), self._trk(1, "rus"), self._trk(2, "jpn")],
                  "video": {"codec": "av1", "res": "2160p", "hdr": "hdr10"}}
        p = cfg_with(codec_order=["av1", "hevc"])
        p["audio"].update(remove_languages=["rus", "jpn"], keep_original_language=keep_orig)
        plan, why = prefs.plan(p, orig, cur, [better])
        self.assertIsNotNone(plan, why)
        return plan

    def test_original_language_is_never_removed(self):
        plan = self._lang_plan("jpn")
        self.assertEqual(sorted(plan["drop"]), [1])             # rus goes, jpn (original) stays

    def test_original_language_removable_when_unticked(self):
        plan = self._lang_plan("jpn", keep_orig=False)
        self.assertEqual(sorted(plan["drop"]), [1, 2])

    def test_languages_of_current_file_survive_a_video_swap(self):
        cur = {"id": "existing", "kind": "existing", "title": "c", "size_gb": 5,
               "tracks": [self._trk(0, "eng"), self._trk(1, "fra")],
               "video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}}
        av1 = {"id": "a", "kind": "release", "title": "a", "size_gb": 5, "tracks": [self._trk(0, "eng")],
               "video": {"codec": "av1", "res": "2160p", "hdr": "hdr10"}}
        plan, why = prefs.plan(cfg_with(codec_order=["av1", "hevc"]), "eng", cur, [av1])
        self.assertEqual(plan["video_source"], "a")
        self.assertEqual([d["source"] for d in plan["donors"]], ["existing"])
        self.assertEqual(plan["donors"][0]["tracks"], [1])      # the French track comes along


class Protocols(unittest.TestCase):
    class FakeArr:
        def __init__(self, pref, allowed):
            self.p = (pref, allowed)

        def protocol_policy(self, item):
            return self.p

    def cfg(self, mode="arr", sab_on=True, qb=True):
        c = json.loads(json.dumps(config.DEFAULTS))
        c["sabnzbd"].update(enabled=sab_on, url="http://s", api_key="k")
        c["qbittorrent"]["url"] = "http://q" if qb else ""
        c["search"]["protocol_priority"] = mode
        return c

    def test_follow_radarr_prefers_usenet(self):
        self.assertEqual(downloads.usable_protocols(self.cfg(), self.FakeArr("usenet", {"usenet", "torrent"}), {}),
                         ["usenet", "torrent"])

    def test_follow_radarr_prefers_torrent(self):
        self.assertEqual(downloads.usable_protocols(self.cfg(), self.FakeArr("torrent", {"usenet", "torrent"}), {}),
                         ["torrent", "usenet"])

    def test_own_choice_overrides_radarr(self):
        self.assertEqual(downloads.usable_protocols(self.cfg("torrent_first"), self.FakeArr("usenet", {"usenet"}), {}),
                         ["torrent", "usenet"])

    def test_missing_client_is_dropped(self):
        self.assertEqual(downloads.usable_protocols(self.cfg(sab_on=False), self.FakeArr("usenet", {"usenet", "torrent"}), {}),
                         ["torrent"])
        self.assertEqual(downloads.usable_protocols(self.cfg("usenet_only", sab_on=False), self.FakeArr("usenet", {"usenet"}), {}), [])

    def test_radarr_disables_a_protocol(self):
        self.assertEqual(downloads.usable_protocols(self.cfg(), self.FakeArr("usenet", {"usenet"}), {}), ["usenet"])


class SabClient(unittest.TestCase):
    def setUp(self):
        self.s = sab.SAB("http://x", "k")

    def fake(self, queue_slots, history_slots):
        def _get(**p):
            if p["mode"] == "queue":
                return {"queue": {"slots": queue_slots}}
            return {"history": {"slots": history_slots}}
        self.s._get = _get

    def test_downloading(self):
        self.fake([{"nzo_id": "A", "status": "Downloading", "percentage": "40"}], [])
        st = self.s.status("A")
        self.assertEqual((st["state"], round(st["progress"], 2)), ("downloading", 0.4))

    def test_completed_gives_folder(self):
        self.fake([], [{"nzo_id": "A", "status": "Completed", "storage": "/complete/Movie"}])
        st = self.s.status("A")
        self.assertEqual((st["state"], st["path"]), ("completed", "/complete/Movie"))

    def test_failed_and_post_processing_and_gone(self):
        self.fake([], [{"nzo_id": "A", "status": "Failed", "fail_message": "missing articles"}])
        self.assertEqual(self.s.status("A")["state"], "failed")
        self.fake([], [{"nzo_id": "A", "status": "Extracting"}])
        self.assertEqual(self.s.status("A")["state"], "post")
        self.fake([], [])
        self.assertEqual(self.s.status("A")["state"], "gone")


class FullScan(unittest.TestCase):
    def test_full_download_measures_exactly_and_cleans_up(self):
        d = tempfile.mkdtemp(dir=TMP)
        write_wav(f"{d}/a.wav", signal(30, seed=2))
        f = f"{d}/rel.mkv"
        ff("-f", "lavfi", "-i", "testsrc=size=320x180:rate=24:duration=30", "-i", f"{d}/a.wav", "-c:v", "libx264",
           "-c:a", "ac3", "-metadata:s:a:0", "language=eng", f)
        settings = config.Settings(os.path.join(d, "s.json"))
        settings.update({"download": {"keep_versions": False}})
        db = dbmod.DB(os.path.join(d, "t.db"))
        ctx = pipeline.Ctx(settings, db)
        deleted = []
        orig = (downloads.start, downloads.wait_done, downloads.delete)
        downloads.start = lambda cfg, raw, item, title, tag: {"client": "sab", "id": "Z"}
        downloads.wait_done = lambda cfg, h, item, progress, a, b: (progress(100, "x"), f)[1]
        downloads.delete = lambda cfg, hs, why="": deleted.extend(hs)
        try:
            row = {"guid": "g", "title": "Movie.2160p.WEB-DL.DDP5.1.Atmos.H.265", "size": os.path.getsize(f),
                   "protocol": "usenet", "raw": json.dumps({"downloadUrl": "http://n"}), "info": None}
            view = pipeline.scan_release_full(ctx, "radarr-1", {"app": "radarr"}, row, {"guid": "g"})
        finally:
            downloads.start, downloads.wait_done, downloads.delete = orig
        self.assertEqual(view["probed"], 2)
        self.assertEqual(view["video"]["codec"], "h264")           # what the file REALLY is, not the name's claim
        self.assertGreater(view["video"]["kbps"], 0)
        self.assertEqual([a["cls"] for a in view["audio"]], ["ac3"])   # the name said Atmos; the file says plain DD
        self.assertTrue(all(a["confirmed"] for a in view["audio"]))
        self.assertEqual(deleted, [{"client": "sab", "id": "Z"}])


class KeepVersions(unittest.TestCase):
    def _scan(self, keep):
        d = tempfile.mkdtemp(dir=TMP)
        f = f"{d}/rel.mkv"
        write_wav(f"{d}/a.wav", signal(20, seed=3))
        ff("-f", "lavfi", "-i", "testsrc=size=320x180:rate=24:duration=20", "-i", f"{d}/a.wav", "-c:v", "libx264", "-c:a", "ac3", f)
        settings = config.Settings(os.path.join(d, "s.json"))
        settings.update({"download": {"keep_versions": keep}})
        ctx = pipeline.Ctx(settings, dbmod.DB(os.path.join(d, "t.db")))
        deleted = []
        orig = (downloads.start, downloads.wait_done, downloads.delete)
        downloads.start = lambda *a: {"client": "sab", "id": "K"}
        downloads.wait_done = lambda cfg, h, item, progress, a, b: f
        downloads.delete = lambda cfg, hs, why="": deleted.extend(hs)
        try:
            row = {"guid": "g", "title": "Movie.1080p", "size": 1, "protocol": "usenet",
                   "raw": json.dumps({}), "info": None}
            view = pipeline.scan_release_full(ctx, "radarr-1", {"app": "radarr"}, row, {"guid": "g"})
        finally:
            downloads.start, downloads.wait_done, downloads.delete = orig
        return view, deleted

    def test_kept_by_default(self):
        view, deleted = self._scan(True)
        self.assertEqual(deleted, [])
        self.assertTrue(os.path.exists(view["cache"]["path"]))

    def test_exact_bitrate_per_track(self):
        view, _ = self._scan(False)
        self.assertTrue(view["video"].get("exact"))
        self.assertGreater(view["audio"][0]["bitrate"], 0)


class ImportFromArr(unittest.TestCase):
    def test_profile_to_menu(self):
        from audiograft import autoconf
        summ = {"name": "UHD", "resolutions": ["2160p", "1080p"], "min_kbps": 0, "max_kbps": 40000, "min_score": 0,
                "formats": [("AV1", 100), ("x265 HEVC", 50), ("TrueHD ATMOS", 500), ("DD+ ATMOS", 300), ("Bad", -1000), ("DV HDR10", 200)]}
        patch, notes = autoconf.suggest(summ, config.DEFAULTS["preferences"])
        self.assertEqual(patch["video"]["resolution_order"], ["2160p", "1080p"])
        self.assertEqual(patch["video"]["max_mbps"], 40.0)
        self.assertEqual(patch["video"]["codec_order"][0], "av1")
        feats = [r["feature"] for r in patch["audio"]["requirements"]]
        self.assertEqual(feats[0], "truehd_atmos")
        self.assertTrue(notes)

    def test_profile_size_limits_to_kbps(self):
        from audiograft import arr as arrmod
        a = arrmod.Arr("radarr", "http://x", "k")
        calls = {"qualityprofile/1": {"name": "P", "minFormatScore": 5, "formatItems": [],
                                      "items": [{"allowed": True, "quality": {"id": 1, "name": "Bluray-1080p", "resolution": 1080}}]},
                 "qualitydefinition": [{"quality": {"id": 1}, "minSize": 0, "maxSize": 100}]}
        a._req = lambda m, path, **kw: calls[path]
        s = a.profile_summary(1)
        self.assertEqual(s["resolutions"], ["1080p"])
        self.assertEqual(s["max_kbps"], int(100 * 8 * 1048576 / 60 / 1000))
        self.assertEqual(s["min_score"], 5)


class Protection(unittest.TestCase):
    def _run(self, before, after, mode="auto", minscore=0):
        d = tempfile.mkdtemp(dir=TMP)
        settings = config.Settings(os.path.join(d, "s.json"))
        settings.update({"after": {"protect": mode}})
        ctx = pipeline.Ctx(settings, dbmod.DB(os.path.join(d, "t.db")))
        calls = []

        class A:
            def file_score(self, item, path=None): return after
            def min_format_score(self, pid): return minscore
            def protect(self, item): calls.append("protect")
        pipeline.protect_after_swap(ctx, "radarr-1", {"app": "radarr", "profile_id": 1}, settings.get(), A(), before)
        return calls

    def test_score_drop_protects(self):
        self.assertEqual(self._run({"score": 50}, {"score": -20}), ["protect"])

    def test_same_score_left_alone(self):
        self.assertEqual(self._run({"score": 50}, {"score": 60}), [])

    def test_unreadable_score_protects(self):
        self.assertEqual(self._run({"score": 50}, {"score": None}), ["protect"])

    def test_never(self):
        self.assertEqual(self._run({"score": 50}, {"score": -20}, mode="never"), [])

    def test_below_profile_minimum(self):
        self.assertEqual(self._run({"score": None}, {"score": 3}, minscore=10), ["protect"])


class WebSmoke(unittest.TestCase):
    def test_api(self):
        os.environ["AUDIOGRAFT_CONFIG_DIR"] = tempfile.mkdtemp(dir=TMP)
        from audiograft import web
        app = web.create_app()
        c = app.test_client()
        self.assertEqual(c.get("/api/health").status_code, 200)
        self.assertEqual(c.get("/").status_code, 200)
        r = c.post("/api/settings", json={"sabnzbd": {"enabled": True, "url": "http://s", "api_key": "SECRET"},
                                          "search": {"probe_mode": "full"}})
        self.assertEqual(r.status_code, 200)
        got = c.get("/api/settings").get_json()
        self.assertEqual(got["sabnzbd"]["api_key"], "********")        # secrets never leave the server
        self.assertEqual(got["search"]["probe_mode"], "full")
        st = c.get("/api/state").get_json()
        self.assertIn("items", st)


if __name__ == "__main__":
    unittest.main()
