"""Prowlarr search/grab, Radarr/Sonarr score parsing, release-style names, predicted score of a combined file,
renaming the final file."""
import json
import os
import tempfile
import unittest
from unittest import mock

from helpers import ff  # noqa: F401  (puts the project on sys.path)

from audiograft import advisor, arr as arrmod, config, db as dbmod, downloads, media, pipeline, prefs, prowlarr, titles  # noqa: E402

TMP = tempfile.mkdtemp()


def T(cls, ch=8, b=5_000_000):
    return {"cls": cls, "channels": ch, "bitrate": b}


class Titles(unittest.TestCase):
    def test_audio_words_replaced_group_kept(self):
        n = titles.compose_title("Movie.2020.2160p.WEB-DL.DDP5.1.Atmos.H.265-GRP", [T("truehd_atmos")])
        self.assertEqual(n, "Movie.2020.2160p.WEB-DL.H.265.TrueHD.Atmos.7.1-GRP")

    def test_web_dl_dash_is_not_a_group(self):
        n = titles.compose_title("Show.S01E02.1080p.WEB-DL", [T("aac", 2)])
        self.assertTrue(n.endswith("WEB-DL.AAC.2.0"), n)

    def test_movie_called_Ma_is_not_damaged(self):
        n = titles.compose_title("Ma.2019.1080p.BluRay.DTS-HD.MA.5.1.x265-GRP", [T("truehd")])
        self.assertTrue(n.startswith("Ma.2019."), n)
        self.assertNotIn("DTS", n)

    def test_kinds_named_in_the_title(self):
        tr = [T("opus", 6, 128000), T("truehd_atmos"), T("ac3", 6, 640000)]
        n = titles.compose_title("Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-X", tr, 1)
        self.assertIn("TrueHD.Atmos.7.1", n)
        self.assertNotIn("Opus", n)
        self.assertNotIn("DD.5.1", n)
        self.assertIn("DD.5.1", titles.compose_title("Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-X", tr, 2))


class ProwlarrClient(unittest.TestCase):
    def test_download_clients_normalised_and_masked_secrets_dropped(self):
        p = prowlarr.Prowlarr("http://p", "k")
        p._req = lambda m, path, **kw: [
            {"name": "qb", "implementation": "QBittorrent", "enable": True, "fields": [
                {"name": "host", "value": "qbit"}, {"name": "port", "value": 8080}, {"name": "useSsl", "value": False},
                {"name": "username", "value": "me"}, {"name": "password", "value": "********"},
                {"name": "category", "value": "prowlarr"}]},
            {"name": "sab", "implementation": "Sabnzbd", "enable": True, "fields": [
                {"name": "host", "value": "sab"}, {"name": "port", "value": 8080}, {"name": "urlBase", "value": "/sab"},
                {"name": "apiKey", "value": "KEY"}]}]
        qb, sab = p.download_clients()
        self.assertEqual((qb["kind"], qb["password"], qb["username"]), ("qbittorrent", "", "me"))
        self.assertEqual(prowlarr.client_url(qb), "http://qbit:8080")
        self.assertEqual((sab["kind"], sab["api_key"], prowlarr.client_url(sab)), ("sabnzbd", "KEY", "http://sab:8080/sab"))

    def test_name_matching(self):
        self.assertTrue(prowlarr.same_name("Movie 2020 2160p WEB-DL", "Movie.2020.2160p.WEB-DL"))
        self.assertFalse(prowlarr.same_name("Other.Film.2019.1080p", "Movie.2020.2160p.WEB-DL"))

    def test_search_query_and_params(self):
        seen = {}
        p = prowlarr.Prowlarr("http://p", "k")
        p._req = lambda m, path, **kw: seen.update(path=path, **kw) or []
        p.search("Movie 2020")
        self.assertEqual(seen["path"], "search")
        self.assertEqual(seen["params"]["categories"], [2000])
        p.search("Show S01E02", tv=True)
        self.assertEqual(seen["params"]["categories"], [5000])


class ArrParse(unittest.TestCase):
    def test_radarr_parse(self):
        a = arrmod.Arr("radarr", "http://r", "k")
        a._req = lambda m, path, **kw: {"movie": {"id": 7}, "customFormatScore": 1500,
                                         "customFormats": [{"name": "DV"}], "languages": [{"name": "English"}]}
        info = a.parse("Movie.2020.2160p")
        self.assertEqual((info["score"], info["formats"]), (1500, ["DV"]))
        self.assertTrue(a.is_same_item(info, {"arr_id": 7}))
        self.assertFalse(a.is_same_item(info, {"arr_id": 8}))

    def test_sonarr_parse_matches_episode(self):
        a = arrmod.Arr("sonarr", "http://s", "k")
        a._req = lambda m, path, **kw: {"series": {"id": 3}, "episodes": [{"id": 31}], "customFormatScore": -10}
        info = a.parse("Show.S01E01")
        self.assertTrue(a.is_same_item(info, {"search_id": 31}))
        self.assertFalse(a.is_same_item(info, {"search_id": 32}))
        self.assertEqual(info["score"], -10)


class ProwlarrSearchFlow(unittest.TestCase):
    def test_only_this_movie_kept_with_its_score(self):
        d = tempfile.mkdtemp(dir=TMP)
        settings = config.Settings(os.path.join(d, "s.json"))
        ctx = pipeline.Ctx(settings, dbmod.DB(os.path.join(d, "t.db")))

        class P:
            def search(self, q, tv=False, limit=200):
                self.q = q
                return [{"guid": "a", "title": "Movie.2020.2160p.WEB-DL", "protocol": "usenet", "indexerId": 1},
                        {"guid": "b", "title": "Other.Film.2019.1080p", "protocol": "torrent", "indexerId": 2}]

        class A:
            def parse(self, title):
                return {"score": 900 if "Movie" in title else 5, "formats": ["X"], "languages": [{"name": "English"}],
                        "match": {"movie": 7 if "Movie" in title else 99}}

            def is_same_item(self, info, item):
                return info["match"]["movie"] == item["arr_id"]
        pp = P()
        ctx.prowlarr = lambda: pp
        ctx.arr = lambda k: A()
        item = {"app": "radarr", "arr_id": 7, "title": "Movie (2020)"}
        out = pipeline.prowlarr_releases(ctx, "radarr-7", item, A())
        self.assertEqual(pp.q, "Movie 2020")
        self.assertEqual([r["guid"] for r in out], ["a"])
        self.assertEqual((out[0]["customFormatScore"], out[0]["prowlarr"]), (900, True))

    def test_grab_goes_through_prowlarr_then_client_is_searched_by_name(self):
        cfg = json.loads(json.dumps(config.DEFAULTS))
        cfg["prowlarr"].update(enabled=True, url="http://p", api_key="k")
        cfg["search"]["grab_via"] = "auto"
        calls = []

        class P:
            def grab(self, rel):
                calls.append(("grab", rel))

        class S:
            def find_by_name(self, same, since, timeout=120):
                calls.append(("find", same("Movie.2020.2160p.WEB-DL")))
                return "NZO1"
        orig = downloads.prowlarr_client, downloads.sab_client
        downloads.prowlarr_client, downloads.sab_client = lambda c: P(), lambda c: S()
        try:
            h = downloads.start(cfg, {"prowlarr": True, "guid": "g", "indexerId": 3, "protocol": "usenet"},
                                {"app": "radarr"}, "Movie 2020 2160p WEB-DL", "tag")
        finally:
            downloads.prowlarr_client, downloads.sab_client = orig
        self.assertEqual(h, {"client": "sab", "id": "NZO1"})
        self.assertEqual(calls, [("grab", {"guid": "g", "indexerId": 3}), ("find", True)])

    def test_direct_mode_does_not_use_prowlarr(self):
        cfg = json.loads(json.dumps(config.DEFAULTS))
        cfg["prowlarr"].update(enabled=True, url="http://p", api_key="k")
        cfg["search"]["grab_via"] = "direct"
        self.assertFalse(downloads.grab_via_prowlarr(cfg))


def _src(i, title, cls_list, codec="hevc", hdr="hdr10", kind="release"):
    ts = []
    for n, (cls, ch) in enumerate(cls_list):
        t = media.AudioTrack(ordinal=n, codec=cls, cls=cls, channels=ch, lang="eng", bitrate=3_000_000)
        t.features = sorted(media.features_of(cls))
        ts.append(t)
    return {"id": i, "kind": kind, "title": title, "size_gb": 10, "tracks": ts,
            "video": {"codec": codec, "res": "2160p", "hdr": hdr}}


class FrankensteinScore(unittest.TestCase):
    def scorer(self):
        def f(src, tracks):
            n = titles.compose_title(src["title"], [{"cls": t.cls, "channels": t.channels, "bitrate": t.bitrate} for t in tracks], 1)
            s = 0
            s += 1500 if ".DV." in n else 0
            s += 3000 if "TrueHD.Atmos" in n else 0
            s -= 2000 if "Opus" in n else 0
            return s, n
        return f

    def menu(self):
        p = json.loads(json.dumps(config.DEFAULTS["preferences"]))     # completely empty menu
        return p

    def test_negative_release_is_fixed_by_replacing_its_audio(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-A", [("ddp", 6)], kind="existing")
        dv = _src("R", "Movie.2020.2160p.WEB-DL.DV.HDR10.AV1.Opus.5.1-B", [("opus", 6)], codec="av1", hdr="dv")
        atmos = _src("D", "Movie.2020.2160p.BluRay.HEVC.TrueHD.Atmos.7.1-C", [("truehd_atmos", 8)])
        plan, why = prefs.plan(self.menu(), "eng", cur, [dv, atmos], scorer=self.scorer(), arr_weight=1.0)
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "R")                       # DV copy, which alone would score -500
        self.assertEqual([d["source"] for d in plan["donors"]], ["D"])    # its Opus is replaced by the Atmos track
        self.assertEqual(plan["arr_score"], 4500)
        self.assertEqual(titles.compose_title(plan["base_title"], plan["final_audio"], 1),
                         "Movie.2020.2160p.WEB-DL.DV.HDR10.AV1.TrueHD.Atmos.7.1-B")

    def test_weight_zero_ignores_scores(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-A", [("ddp", 6)], kind="existing")
        atmos = _src("D", "Movie.2020.2160p.BluRay.HEVC.TrueHD.Atmos.7.1-C", [("truehd_atmos", 8)])
        plan, why = prefs.plan(self.menu(), "eng", cur, [atmos], scorer=self.scorer(), arr_weight=0)
        self.assertIsNone(plan)

    def test_minimum_profile_score_is_checked_on_the_combined_file(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-A", [("ddp", 6)], kind="existing")
        opus = _src("R", "Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-B", [("opus", 6)], codec="av1")
        plan, why = prefs.plan(self.menu(), "eng", cur, [opus], scorer=self.scorer(), arr_weight=1.0, min_score=0)
        self.assertIsNone(plan)         # the only candidate would score -2000, under the profile minimum


class RenameOnReplace(unittest.TestCase):
    def test_new_file_gets_new_name_and_old_is_backed_up(self):
        d = tempfile.mkdtemp(dir=TMP)
        target, tmpf, new = f"{d}/Old.mkv", f"{d}/x.tmp", f"{d}/New.Name.mkv"
        open(target, "w").write("old")
        open(tmpf, "w").write("new")
        d2 = tempfile.mkdtemp(dir=TMP)
        ctx = pipeline.Ctx(config.Settings(os.path.join(d2, "s.json")), dbmod.DB(os.path.join(d2, "t.db")))
        cfg = ctx.cfg()
        cfg["after"]["keep_backup"] = True
        final = pipeline.replace(ctx, "radarr-1", target, tmpf, cfg, new)
        self.assertEqual(final, new)
        self.assertEqual(open(new).read(), "new")
        self.assertFalse(os.path.exists(target))
        self.assertEqual(open(target + ".audiograft-bak").read(), "old")


class Defaults(unittest.TestCase):
    def test_prowlarr_secret_is_masked(self):
        d = tempfile.mkdtemp(dir=TMP)
        s = config.Settings(os.path.join(d, "s.json"))
        s.update({"prowlarr": {"enabled": True, "url": "http://p", "api_key": "SECRET"}})
        self.assertEqual(s.masked()["prowlarr"]["api_key"], "********")
        self.assertEqual(s.get()["prowlarr"]["api_key"], "SECRET")


class NeverLower(unittest.TestCase):
    def test_planner_refuses_combination_rated_lower(self):
        sc = FrankensteinScore().scorer()
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DV.TrueHD.Atmos.7.1-A", [("truehd_atmos", 8)], hdr="dv", kind="existing")
        worse = _src("R", "Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-B", [("opus", 6)], codec="av1")
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu["video"]["codec_order"] = ["av1", "hevc"]              # the menu likes AV1...
        plan, why = prefs.plan(menu, "eng", cur, [worse], scorer=sc, arr_weight=1.0, no_lower=True)
        self.assertIsNone(plan)                                      # ...but the file would be rated lower

    def test_revert_puts_the_original_back(self):
        d = tempfile.mkdtemp(dir=TMP)
        target, final, backup = f"{d}/Old.mkv", f"{d}/New.mkv", f"{d}/Old.mkv.audiograft-bak"
        for p_, t in ((final, "new"), (backup, "old")):
            with open(p_, "w") as f:
                f.write(t)
        d2 = tempfile.mkdtemp(dir=TMP)
        ctx = pipeline.Ctx(config.Settings(os.path.join(d2, "s.json")), dbmod.DB(os.path.join(d2, "t.db")))
        ctx.db.upsert_item("radarr-1", app="radarr", arr_id=1, search_id=1, title="M", path=target, size=1, mtime=1,
                           orig_lang="eng", status="running")

        class A:
            def rescan(self, item): return 1
            def wait_command(self, c): return "completed"
        ctx.arr = lambda k: A()
        pipeline.revert_swap(ctx, "radarr-1", ctx.db.get_item("radarr-1"), final, target, backup)
        self.assertTrue(os.path.exists(target))
        self.assertFalse(os.path.exists(final))
        self.assertFalse(os.path.exists(backup))

    def test_protected_when_radarr_would_still_look_for_an_upgrade(self):
        d = tempfile.mkdtemp(dir=TMP)
        ctx = pipeline.Ctx(config.Settings(os.path.join(d, "s.json")), dbmod.DB(os.path.join(d, "t.db")))
        ctx.profile_summary = lambda app, pid: {"cutoff_score": 1000, "upgrade_allowed": True}
        cfg = ctx.cfg()
        cfg["after"]["protect"] = "auto"                # the default is "never" (the file stays monitored); "auto" is still available
        calls = []

        class A:
            def min_format_score(self, pid): return 0
            def protect(self, item): calls.append("protect")
        pipeline.protect_after_swap(ctx, "radarr-1", {"app": "radarr", "profile_id": 1}, cfg, A(),
                                    {"score": 50}, after={"score": 60, "cutoff_not_met": False})
        self.assertEqual(calls, ["protect"])            # 60 < 1000: Radarr would keep searching and could replace the file

    def test_not_protected_when_cutoff_reached(self):
        d = tempfile.mkdtemp(dir=TMP)
        ctx = pipeline.Ctx(config.Settings(os.path.join(d, "s.json")), dbmod.DB(os.path.join(d, "t.db")))
        ctx.profile_summary = lambda app, pid: {"cutoff_score": 100, "upgrade_allowed": True}
        calls = []

        class A:
            def min_format_score(self, pid): return 0
            def protect(self, item): calls.append("protect")
        pipeline.protect_after_swap(ctx, "radarr-1", {"app": "radarr", "profile_id": 1}, ctx.cfg(), A(),
                                    {"score": 50}, after={"score": 600, "cutoff_not_met": False})
        self.assertEqual(calls, [])


class AdvisorTest(unittest.TestCase):
    class FakeArr:
        CF = {"DV": 1500, "HDR10": 500, "No AV1": -1000, "Atmos": 3000}

        def parse(self, title):
            f = set()
            if ".DV" in title:
                f.add("DV")
            if "HDR10." in title or title.endswith("HDR10"):
                f.add("HDR10")
            if ".AV1" in title:
                f.add("No AV1")
            if "TrueHD.Atmos" in title:
                f.add("Atmos")
            return {"score": sum(self.CF[x] for x in f), "formats": list(f), "languages": [], "match": {"movie": 1}}

        def is_same_item(self, info, item):
            return True

    def run_analysis(self, menu_edit):
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu_edit(menu)
        summary = {"name": "UHD", "formats": list(self.FakeArr.CF.items()), "min_score": 0, "cutoff_score": 20000,
                   "upgrade_allowed": True}
        return advisor.analyse(self.FakeArr(), "radarr", summary, {"title": "Movie (2020)", "arr_id": 1, "search_id": 1}, menu)

    def test_conflict_between_menu_and_profile_is_explained(self):
        def edit(m):
            m["video"]["codec_order"] = ["av1", "hevc"]            # you prefer AV1 but the profile punishes it
            m["video"]["hdr_order"] = ["dv", "hdr10"]
            m["audio"]["requirements"] = [{"language": "original", "feature": "truehd_atmos", "level": "important"}]
        rep = self.run_analysis(edit)
        texts = " | ".join(a["text"] for a in rep["advice"])
        self.assertIn("You prefer av1 over hevc", texts)
        self.assertIn("'No AV1' (-1000)", texts)
        self.assertGreaterEqual(rep["best_any"]["score"], rep["best_menu"]["score"])
        dv = next(r for r in rep["groups"]["hdr"] if r["value"] == "dv")
        self.assertEqual((dv["delta"], dv["gained"]), (1500, ["DV"]))

    def test_cutoff_warning_when_menu_cannot_reach_it(self):
        rep = self.run_analysis(lambda m: m["video"].update(hdr_ban=["dv"], codec_ban=["av1"]))
        self.assertTrue(any("cutoff" in a["text"].lower() and a["level"] == "warn" for a in rep["advice"]))

    def test_banned_but_rewarded_is_flagged(self):
        rep = self.run_analysis(lambda m: m["video"].update(hdr_ban=["dv"]))
        self.assertTrue(any("banned dv" in a["text"] for a in rep["advice"]))

    def test_french(self):
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu["video"]["hdr_ban"] = ["dv"]
        summary = {"name": "UHD", "formats": list(self.FakeArr.CF.items()), "min_score": 0, "cutoff_score": 0}
        rep = advisor.analyse(self.FakeArr(), "radarr", summary, {"title": "Movie (2020)", "arr_id": 1, "search_id": 1}, menu, "fr")
        self.assertTrue(any("banni" in a["text"] for a in rep["advice"]))


class RemuxCap(unittest.TestCase):
    GB = 1 << 30

    def ctx_with(self, rels, **cap):
        d = tempfile.mkdtemp(dir=TMP)
        st = config.Settings(os.path.join(d, "s.json"))
        st.update({"preferences": {"video": {"remux_cap": {"enabled": True, **cap}}}})
        ctx = pipeline.Ctx(st, dbmod.DB(os.path.join(d, "t.db")))
        for i, (title, gb, extra) in enumerate(rels):
            ctx.db.save_release("radarr-1", {"guid": f"g{i}", "title": title, "size": int(gb * self.GB),
                                             "protocol": "usenet", **extra})
        return ctx

    RELS = [("Movie.2020.2160p.BluRay.REMUX.HEVC.TrueHD-A", 80, {}), ("Movie.2020.2160p.UHD.BluRay.Remux.DV-B", 60, {}),
            ("Movie.2020.2160p.BluRay.REMUX.HDR-C", 70, {}), ("Movie.2020.1080p.BluRay.REMUX.AVC-D", 30, {}),
            ("Movie.2020.2160p.WEB-DL.DDP5.1.H.265-E", 15, {}), ("Movie.2020.Season.Pack.2160p.REMUX-F", 900, {"fullSeason": True})]
    CUR = {"title": "Movie (2020)", "video": {"res": "2160p"}, "size_gb": 40}

    def caps(self, **cap):
        ctx = self.ctx_with(self.RELS, **cap)
        return pipeline.remux_caps(ctx, "radarr-1", self.CUR, ctx.cfg()["preferences"])

    def test_on_at_50_percent_by_default_and_can_be_turned_off(self):
        d = tempfile.mkdtemp(dir=TMP)
        st = config.Settings(os.path.join(d, "s.json"))
        self.assertEqual((st.get()["preferences"]["video"]["remux_cap"]["enabled"],
                          st.get()["preferences"]["video"]["remux_cap"]["percent"]), (True, 50))
        st.update({"preferences": {"video": {"remux_cap": {"enabled": False}}}})
        ctx = pipeline.Ctx(st, dbmod.DB(os.path.join(d, "t.db")))
        self.assertEqual(pipeline.remux_caps(ctx, "radarr-1", self.CUR, ctx.cfg()["preferences"]), {})

    def test_largest_same_resolution_only(self):
        c = self.caps(percent=50, reference="largest")
        self.assertAlmostEqual(c["2160p"]["cap"], 40.0)            # 50% of the 80 GB remux
        self.assertAlmostEqual(c["1080p"]["cap"], 15.0)            # its own resolution has its own reference
        self.assertEqual(c["2160p"]["n"], 3)                       # WEB-DL and the season pack are not counted

    def test_median_and_average(self):
        self.assertAlmostEqual(self.caps(percent=50, reference="median")["2160p"]["ref"], 70)
        self.assertAlmostEqual(self.caps(percent=60, reference="average")["2160p"]["cap"], 70 * 0.6)

    def test_planner_rejects_files_over_the_cap(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-A", [("ddp", 6)], kind="existing")
        cur["size_gb"], cur["duration"] = 20, 7200
        big = _src("B", "Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-B", [("opus", 6)], codec="av1")
        big["size_gb"] = 45
        ok = _src("S", "Movie.2020.2160p.WEB-DL.AV1.Opus.5.1-S", [("opus", 6)], codec="av1")
        ok["size_gb"] = 30
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu["video"]["codec_order"] = ["av1", "hevc"]
        plan, why = prefs.plan(menu, "eng", cur, [big, ok], size_caps={"2160p": {"cap": 40.0, "ref": 80, "n": 1}})
        self.assertEqual(plan["video_source"], "S")
        self.assertLessEqual(plan["est_size_gb"], 40)
        plan, why = prefs.plan(menu, "eng", cur, [big], size_caps={"2160p": {"cap": 40.0, "ref": 80, "n": 1}})
        self.assertIsNone(plan)                                     # only candidate is too big: keep the current file

    def test_percent_by_codec_and_hdr(self):
        rc = {"percent": 50, "rules": [{"codec": "av1", "hdr": "any", "percent": 30},
                                       {"codec": "hevc", "hdr": "sdr", "percent": 40},
                                       {"codec": "any", "hdr": "sdr", "percent": 35}]}
        P = prefs.cap_percent
        self.assertEqual(P(rc, {"codec": "av1", "hdr": "hdr10"}), 30)
        self.assertEqual(P(rc, {"codec": "hevc", "hdr": "sdr"}), 40)
        self.assertEqual(P(rc, {"codec": "hevc", "hdr": "hdr10"}), 50)       # no rule: the default share
        self.assertEqual(P(rc, {"codec": "h264", "hdr": "sdr"}), 35)
        self.assertEqual(P(rc, {"codec": "hevc", "hdr": "dv"}), 50)

    def test_planner_uses_the_share_of_the_codec(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.DDP5.1.H.264-A", [("ddp", 6)], codec="h264", kind="existing")
        cur["size_gb"], cur["duration"] = 20, 7200
        av1 = _src("A", "Movie.2020.2160p.WEB-DL.AV1.DDP5.1-A", [("ddp", 6)], codec="av1")
        av1["size_gb"] = 30                                         # 30 GB is 37% of an 80 GB remux
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu["video"]["codec_order"] = ["av1", "h264"]
        caps = {"2160p": {"cap": 40.0, "ref": 80, "n": 1}}
        plan, _ = prefs.plan(menu, "eng", cur, [av1], size_caps=caps)
        self.assertIsNotNone(plan)                                  # default share 50% = 40 GB: fits
        menu["video"]["remux_cap"]["rules"] = [{"codec": "av1", "hdr": "any", "percent": 30}]
        plan, _ = prefs.plan(menu, "eng", cur, [av1], size_caps=caps)
        self.assertIsNone(plan)                                     # AV1 may only use 30% = 24 GB

    def test_audio_added_counts_in_the_estimate(self):
        cur = _src("existing", "Movie.2020.2160p.WEB-DL.H.265-A", [("ddp", 6)], kind="existing")
        cur["size_gb"], cur["duration"] = 20, 7200
        atmos = _src("D", "Movie.2020.2160p.BluRay.TrueHD.Atmos-D", [("truehd_atmos", 8)])
        atmos["size_gb"] = 30
        for t in atmos["tracks"]:
            t.bitrate = 5_000_000                                   # about 4.2 GB for 2 hours
        menu = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        menu["audio"]["requirements"] = [{"language": "original", "feature": "truehd_atmos", "level": "important"}]
        plan, _ = prefs.plan(menu, "eng", cur, [atmos], size_caps={"2160p": {"cap": 22.0, "ref": 44, "n": 1}})
        self.assertIsNone(plan)                                     # existing video 20 GB + 4.2 GB of Atmos > 22 GB
        plan, _ = prefs.plan(menu, "eng", cur, [atmos], size_caps={"2160p": {"cap": 26.0, "ref": 52, "n": 1}})
        self.assertIsNotNone(plan)


if __name__ == "__main__":
    unittest.main()


class DirectByDefault(unittest.TestCase):
    def test_default_sends_directly_so_radarr_never_sees_it(self):
        cfg = json.loads(json.dumps(config.DEFAULTS))
        cfg["prowlarr"].update(enabled=True, url="http://p", api_key="k")
        self.assertFalse(downloads.grab_via_prowlarr(cfg))
        self.assertEqual(cfg["sabnzbd"]["category"], "audiograft")


class ApprovalLane(unittest.TestCase):
    def test_replace_jobs_use_their_own_queue(self):
        from audiograft.worker import Worker
        w = Worker.__new__(Worker)
        import queue as _q
        w.q, w.q2 = _q.Queue(), _q.Queue()
        w.lock = __import__("threading").Lock(); w.queued = set(); w.running = set()
        w.paused = True
        w.submit("scan")
        self.assertEqual(w.q.qsize(), 0)
        self.assertEqual(w.q2.qsize(), 1)


class PinnedFirst(unittest.TestCase):
    def test_pinned_file_goes_to_the_front(self):
        from audiograft.worker import Worker
        w = Worker.__new__(Worker)
        w.pinned = ["b"]
        class Db:
            def due_items(self, t): return [{"key": "a", "checked": 0, "current": None}, {"key": "b", "checked": 0, "current": None}]
        class Ctx:
            db = Db()
            def cfg(self): return {"recheck_days": 30, "search_order": "oldest"}
        w.ctx = Ctx()
        self.assertEqual([i["key"] for i in w.due_items()], ["b", "a"])


class JournalFeed(unittest.TestCase):
    def test_history_feed_and_stats(self):
        from audiograft.db import DB
        d = tempfile.mkdtemp()
        db = DB(os.path.join(d, "t.db"))
        db.upsert_item("radarr:1", app="radarr", arr_id=1, title="Film A", path="/x", size=1, mtime=1)
        db.add_history("radarr:1", "checked_names", "5 versions seen, nothing better")
        db.add_history("radarr:1", "upgrade_possible", "HEVC")
        r = db.recent_history(5)
        self.assertEqual((r[0]["event"], r[0]["title"]), ("upgrade_possible", "Film A"))
        self.assertEqual(db.history_stats(0), {"checked_names": 1, "upgrade_possible": 1})


class SelfUpdate(unittest.TestCase):
    def _tar(self, version, req="flask\n", broken=False):
        import io, tarfile
        b = io.BytesIO()
        with tarfile.open(fileobj=b, mode="w:gz") as t:
            def add(name, text):
                d = text.encode(); i = tarfile.TarInfo("audiograft-main/" + name); i.size = len(d); t.addfile(i, io.BytesIO(d))
            add("requirements.txt", req)
            add("audiograft/__init__.py", f'VERSION = "{version}"\n')
            add("audiograft/web.py", "import nothing_here_exists\n" if broken else "x = 1\n")
        return b.getvalue()

    def _env(self):
        from audiograft import selfupdate
        d = tempfile.mkdtemp()
        img = os.path.join(d, "app"); os.makedirs(os.path.join(img, "audiograft"))
        open(os.path.join(img, "requirements.txt"), "w").write("flask\n")
        open(os.path.join(img, "audiograft", "__init__.py"), "w").write('VERSION = "base"\n')
        os.environ["AUDIOGRAFT_IMAGE_DIR"] = img
        os.environ["AUDIOGRAFT_CONFIG_DIR"] = os.path.join(d, "conf")
        os.makedirs(os.environ["AUDIOGRAFT_CONFIG_DIR"])
        return selfupdate

    def test_install_ok(self):
        su = self._env()
        self.assertEqual(su.install(lambda: self._tar("new")), "new")
        self.assertTrue(su.has_overlay())
        self.assertEqual(open(os.path.join(su.overlay_dir(), "BASE")).read(), "base")

    def test_broken_code_is_refused_and_nothing_changes(self):
        su = self._env()
        with self.assertRaises(su.UpdateError):
            su.install(lambda: self._tar("new", broken=True))
        self.assertFalse(su.has_overlay())

    def test_new_packages_need_an_image(self):
        su = self._env()
        with self.assertRaises(su.NeedsImage):
            su.install(lambda: self._tar("new", req="flask\nnumpy\n"))


class ManyCopiesDoNotHideTheGoodCombination(unittest.TestCase):
    def test_keep_my_video_and_add_atmos_with_dozens_of_duplicates(self):
        def scorer(src, tracks):
            n = titles.compose_title(src["title"], [{"cls": t.cls, "channels": t.channels, "bitrate": t.bitrate} for t in tracks])
            return (2500 if "hallowed" in n else 0) + (1500 if ".DV." in n else 0) + (100 if "TrueHD.Atmos" in n else 0) + (1535 if "FraMeSToR" in n else 0), n
        cur = _src("existing", "A.Quiet.Place.2018.PROPER.UHD.BluRay.2160p.DDP.7.1.DV.HDR.x265-hallowed", [("ddp", 8)], hdr="dv", kind="existing")
        cands = []
        for i in range(14):
            c = _src(f"R{i}", "A.Quiet.Place.2018.UHD.BluRay.2160p.TrueHD.Atmos.7.1.DV.HEVC.REMUX-FraMeSToR", [("truehd_atmos", 8)], hdr="dv")
            c["size_gb"] = 52
            cands.append(c)
        for i in range(10):
            c = _src(f"H{i}", "A.Quiet.Place.2018.PROPER.UHD.BluRay.2160p.DDP.7.1.DV.HDR.x265-hallowed", [("ddp", 8)], hdr="dv")
            c["raw"] = {"customFormatScore": 4040}
            cands.append(c)
        p = json.loads(json.dumps(config.DEFAULTS["preferences"]))
        p["audio"].update(languages=["original"], pair_lossless=True)
        trace = []
        plan, why = prefs.plan(p, "eng", cur, cands, scorer=scorer, arr_weight=1.0, no_lower=True, trace=trace)
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "existing")
        self.assertTrue(any("counted once" in t for t in trace))
        self.assertTrue(any(t.startswith("Keeping your video") for t in trace))


class NoSecondDownload(unittest.TestCase):
    def test_same_release_from_another_indexer_is_not_downloaded_again(self):
        a = {"id": "g1", "title": "42.2013.1080p.BluRay.DTS.x264-TayTO", "size_gb": 8.6}
        b = {"id": "g2", "title": "42 2013 1080p BluRay DTS x264-TayTO", "size_gb": 8.6}
        c = {"id": "g3", "title": "Other.Release", "size_gb": 9.0}
        self.assertEqual(prefs.dupe_name(a), prefs.dupe_name(b))
        self.assertNotEqual(prefs.dupe_name(a), prefs.dupe_name(c))


class TorrentLinkHandling(unittest.TestCase):
    """The .torrent is fetched by Audiograft and given to qBittorrent as a file (or magnet), not as a link qBittorrent may not reach."""

    def _resp(self, status=200, body=b"", loc=""):
        r = mock.Mock()
        r.status_code, r.content, r.headers = status, body, ({"Location": loc} if loc else {})
        return r

    def test_file_is_uploaded(self):
        from audiograft import qbit
        torrent = b"d8:announce20:http://t.example/a/b4:infod4:name1:xee"
        q = qbit.QBit("http://x:1")
        calls = []
        q._call = lambda m, p, **kw: calls.append((p, kw)) or mock.Mock(text="Ok.")
        with mock.patch.object(qbit.requests, "get", return_value=self._resp(body=torrent)):
            q.add("http://prowlarr/1/download?apikey=k", "audiograft", "tag")
        self.assertIn("torrents", calls[0][1]["files"])
        self.assertNotIn("urls", calls[0][1]["data"])

    def test_redirect_to_magnet(self):
        from audiograft import qbit
        with mock.patch.object(qbit.requests, "get", return_value=self._resp(302, loc="magnet:?xt=urn:btih:abc")):
            self.assertEqual(qbit.fetch_torrent("http://p/1"), ("magnet", "magnet:?xt=urn:btih:abc"))

    def test_web_page_is_explained(self):
        from audiograft import qbit
        with mock.patch.object(qbit.requests, "get", return_value=self._resp(body=b"<html>Login</html>")):
            with self.assertRaises(qbit.QbitError):
                qbit.fetch_torrent("http://p/1")


class JanitorCleansTheDownloadDrive(unittest.TestCase):
    def setUp(self):
        from audiograft import janitor  # noqa: F401
        self.d = tempfile.mkdtemp()
        self.db = dbmod.DB(os.path.join(self.d, "a.db"))
        self.cfg = config.Settings().get() if hasattr(config, "Settings") else None

    def _ctx(self, sab_jobs, deleted):
        cfg = config.Settings(os.path.join(self.d, "s.json")).get() if False else None
        from audiograft import janitor
        c = mock.Mock()
        c.db = self.db
        base = config.Settings().get()
        base["sabnzbd"].update({"enabled": True, "url": "http://sab", "category": "audiograft"})
        base["qbittorrent"].update({"url": "", "category": "audiograft"})
        c.cfg.return_value = base
        fake = mock.Mock()
        fake.jobs.return_value = sab_jobs
        fake.delete.side_effect = lambda i: deleted.append(i)
        return c, fake, janitor

    def test_orphans_removed_but_waiting_plan_and_other_categories_kept(self):
        self.db.upsert_item("radarr-1", app="radarr", title="A", status="awaiting_approval", path="/lib/A/A.mkv",
                            plan=json.dumps({"downloads": [{"guid": "g", "handle": {"client": "sab", "id": "KEEP"}}]}))
        self.db.upsert_item("radarr-2", app="radarr", title="B", status="wanted", path="/lib/B/B.mkv")
        deleted = []
        ctx, fake, janitor = self._ctx([
            {"id": "KEEP", "name": "x", "where": "history", "done": 1.0, "path": None},
            {"id": "ORPHAN", "name": "y", "where": "history", "done": 1.0, "path": None},
            {"id": "QUEUED", "name": "z", "where": "queue", "done": None, "path": None}], deleted)
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            janitor.sweep(ctx, startup=True)
        self.assertEqual(sorted(deleted), ["ORPHAN", "QUEUED"])

    def test_running_item_downloads_are_protected_while_working(self):
        self.db.upsert_item("radarr-1", app="radarr", title="A", status="running", path="/lib/A/A.mkv")
        self.db.dl_add("sab", "BUSY", "radarr-1", "t")
        deleted = []
        ctx, fake, janitor = self._ctx([{"id": "BUSY", "name": "x", "where": "history", "done": 1.0, "path": None}], deleted)
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            janitor.sweep(ctx, aggressive=True)
        self.assertEqual(deleted, [])

    def test_leftover_folder_removed_but_never_library_files(self):
        lib = os.path.join(self.d, "movies", "Film (2020)")
        dl = os.path.join(self.d, "downloads", "complete", "Film.2020.REMUX")
        os.makedirs(lib), os.makedirs(dl)
        open(os.path.join(dl, "big.mkv"), "w").write("x")
        open(os.path.join(lib, "Film.mkv"), "w").write("x")
        self.db.upsert_item("radarr-9", app="radarr", title="Film", status="wanted", path=os.path.join(lib, "Film.mkv"))
        self.db.dl_add("sab", "GONE", "radarr-9", "t")
        self.db.dl_root("sab", "GONE", dl)
        self.db.x("UPDATE downloads SET started=? WHERE ref='sab:GONE'", (1.0,))     # an old download, not a fresh one
        self.db.dl_add("sab", "BAD", "radarr-9", "t")
        self.db.dl_root("sab", "BAD", lib)                 # a wrong root that contains a library file
        ctx, fake, janitor = self._ctx([], [])
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            janitor.sweep(ctx, startup=True)
        self.assertFalse(os.path.exists(dl))
        self.assertTrue(os.path.exists(os.path.join(lib, "Film.mkv")))

    def test_failed_delete_is_reported_not_hidden(self):
        fake = mock.Mock()
        fake.delete.side_effect = RuntimeError("boom")
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            failed = downloads.delete(config.Settings().get(), [{"client": "sab", "id": "X"}])
        self.assertEqual(len(failed), 1)

    def test_long_term_memory_keeps_names_not_files(self):
        self.db.add_source("radarr-1", "A", "A.2009.REMUX-GRP", "NZBgeek", "usenet", 38.2, ["audio eng truehd_atmos"], "applied")
        r = self.db.q("SELECT * FROM sources_used")[0]
        self.assertEqual((r["indexer"], r["outcome"]), ("NZBgeek", "applied"))


class InterruptedSwapIsRepaired(unittest.TestCase):
    """If Audiograft stops between 'original moved to backup' and 'new file in place', the film must come back."""

    def _setup(self, with_new=False):
        from audiograft import finalize
        d = tempfile.mkdtemp()
        folder = os.path.join(d, "Film (2020)")
        os.makedirs(folder)
        target = os.path.join(folder, "Film.mkv")
        db = dbmod.DB(os.path.join(d, "a.db"))
        db.upsert_item("radarr-1", app="radarr", title="Film", status="wanted", path=target)
        open(target + ".audiograft-bak", "w").write("original")
        if with_new:
            open(os.path.join(folder, "Film [new].mkv"), "w").write("new")
        ctx = mock.Mock()
        ctx.db, ctx.cfg.return_value = db, config.Settings().get()
        return finalize, ctx, target

    def test_original_put_back(self):
        finalize, ctx, target = self._setup()
        self.assertEqual(finalize.recover_interrupted_swaps(ctx), 1)
        self.assertEqual(open(target).read(), "original")

    def test_nothing_done_when_the_new_file_is_already_there(self):
        finalize, ctx, target = self._setup(with_new=True)
        self.assertEqual(finalize.recover_interrupted_swaps(ctx), 0)
        self.assertFalse(os.path.exists(target))


class FailedStepLeavesNoDownload(unittest.TestCase):
    def test_plan_downloads_removed_after_a_skip(self):
        from audiograft import finalize
        d = tempfile.mkdtemp()
        db = dbmod.DB(os.path.join(d, "a.db"))
        plan = {"downloads": [{"guid": "g", "handle": {"client": "sab", "id": "Z1"}}]}
        db.upsert_item("radarr-1", app="radarr", title="F", status="running", path="/x/F.mkv", plan=json.dumps(plan))
        ctx = mock.Mock()
        ctx.db, ctx.cfg.return_value = db, config.Settings().get()
        gone = []
        with mock.patch.object(finalize, "cleanup", side_effect=lambda c, h: gone.extend(h)):
            def boom(c, k):
                raise finalize.Skip("the file changed since the plan was made - search again")
            finalize.run_guarded(ctx, "radarr-1", boom)
        self.assertEqual(gone, [{"client": "sab", "id": "Z1"}])
        self.assertIsNone(db.get_item("radarr-1")["plan"])


class JanitorNeverTouchesSharedCategories(unittest.TestCase):
    def test_radarr_category_is_refused(self):
        from audiograft import janitor
        self.assertEqual(janitor._own_category("movies"), "")
        self.assertEqual(janitor._own_category("TV"), "")
        self.assertEqual(janitor._own_category(""), "")
        self.assertEqual(janitor._own_category("audiograft"), "audiograft")


class JanitorNeverTouchesFreshDownloads(JanitorCleansTheDownloadDrive):
    def test_aggressive_sweep_spares_a_download_finished_minutes_ago(self):
        import time as _t
        self.db.upsert_item("radarr-1", app="radarr", title="A", status="failed", path="/lib/A/A.mkv")   # item not 'running'
        self.db.dl_add("sab", "FRESH", "radarr-1", "t")
        deleted = []
        ctx, fake, janitor = self._ctx([{"id": "FRESH", "name": "x", "where": "history", "done": _t.time() - 120, "path": None}], deleted)
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            janitor.sweep(ctx, aggressive=True)
            janitor.sweep(ctx, startup=True)
        self.assertEqual(deleted, [])

    def test_waiting_item_keeps_its_download(self):
        self.db.upsert_item("radarr-2", app="radarr", title="B", status="wanted", path="/lib/B/B.mkv")
        self.db.dl_add("sab", "W", "radarr-2", "t")
        deleted = []
        ctx, fake, janitor = self._ctx([{"id": "W", "name": "x", "where": "history", "done": 1.0, "path": None}], deleted)
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            janitor.sweep(ctx, startup=True)
        self.assertEqual(deleted, [])

    def test_dry_run_removes_nothing_and_says_what_it_would(self):
        deleted = []
        ctx, fake, janitor = self._ctx([{"id": "ORPHAN", "name": "y", "where": "history", "done": 1.0, "path": None}], deleted)
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            out = janitor.sweep(ctx, startup=True, dry=True)
        self.assertEqual(deleted, [])
        self.assertTrue(out and out[0].startswith("[would remove]"))

    def test_every_removal_is_written_down_with_its_reason(self):
        self.db.dl_add("sab", "X", "radarr-1", "Some.Release")
        downloads.REG["db"] = self.db
        try:
            with mock.patch.object(downloads, "sab_client", return_value=mock.Mock()):
                downloads.delete(config.Settings().get(), [{"client": "sab", "id": "X"}], "download failed: test")
        finally:
            downloads.REG["db"] = None
        rows = self.db.q("SELECT detail FROM history WHERE event='download_removed'")
        self.assertTrue(rows and "download failed: test" in rows[0]["detail"] and "Some.Release" in rows[0]["detail"])
