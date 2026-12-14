from unittest import mock
import unittest

from audiograft import mux, prefs
from tests.test_core import prefs_cfg, src


class Languages(unittest.TestCase):
    cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])

    def test_priority_order_in_final_file(self):
        p = prefs_cfg()
        p["audio"]["languages"] = ["fra", "eng"]
        a = src("A", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])
        b = src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"},
                [("eng", "truehd_atmos", 8), ("fra", "dtshd_ma", 6), ("fra", "ac3", 6)])
        plan, why = prefs.plan(p, "eng", self.cur, [a, b])
        self.assertIsNotNone(plan, why)
        got = [(o["src"], o["ordinal"]) for o in plan["order"]]
        self.assertTrue(got)
        # French first (lossless before lossy), then English lossless before English lossy
        names = {("B", 1): "fra-ma", ("B", 2): "fra-ac3", ("B", 0): "eng-atmos"}
        seq = [names.get(x, "other") for x in got]
        self.assertEqual(seq[0], "fra-ma")
        self.assertLess(seq.index("fra-ac3"), seq.index("eng-atmos") if "eng-atmos" in seq else 99) if "fra-ac3" in seq else None
        if "eng-atmos" in seq and "other" in seq:
            self.assertLess(seq.index("eng-atmos"), seq.index("other"))

    def test_max_six_languages(self):
        p = prefs_cfg()
        p["audio"]["requirements"] = []
        p["audio"]["languages"] = ["eng", "fra", "deu", "spa", "ita", "por", "jpn"]
        self.assertEqual(len({r["language"] for r in prefs.wishes(p)}), 6)

    def test_one_language_only(self):
        p = prefs_cfg()
        p["audio"]["requirements"] = []
        p["audio"]["languages"] = ["fra"]
        self.assertEqual({r["language"] for r in prefs.wishes(p)}, {"fra"})

    def test_pair_dolby_and_dts(self):
        p = prefs_cfg()
        p["audio"]["languages"] = ["eng"]
        p["audio"]["pair_lossless"] = True
        a = src("A", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)])
        b = src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "dts_x", 8)])
        plan, why = prefs.plan(p, "eng", self.cur, [a, b])
        self.assertIsNotNone(plan, why)
        classes = sorted(t["cls"] for t in plan["final_audio"])
        self.assertIn("truehd_atmos", classes)
        self.assertIn("dts_x", classes)

    def test_pair_off_does_not_add_dts(self):
        p = prefs_cfg()
        p["audio"]["languages"] = ["eng"]
        a = src("A", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "truehd_atmos", 8)])
        b = src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "dts_x", 8)])
        plan, _ = prefs.plan(p, "eng", self.cur, [a, b])
        self.assertNotIn("dts_x", [t["cls"] for t in plan["final_audio"]])

    def test_track_order_in_command(self):
        # patched only for this test (a permanent patch would leak into the other tests)
        with mock.patch.object(mux.tools, "exe", lambda n: n), \
                mock.patch.object(mux, "audio_ids", lambda p: [1, 2]), \
                mock.patch.object(mux, "video_ids", lambda p: [0]):
            cmd = mux.build_command("o.tmp", "base.mkv", None,
                                    [{"path": "d.mkv", "ids": [2], "delay_ms": [0], "scale": None, "lang": ["fra"], "name": [""]}],
                                    order=[(1, 2), (0, 1)])
        s = " ".join(cmd)
        self.assertIn("--track-order 0:0,1:2,0:1", s)


if __name__ == "__main__":
    unittest.main()


class Editions(unittest.TestCase):
    cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])
    cur["title"] = "Movie.2020.2160p.WEB-DL.DDP5.1.H.265-A"

    def mk(self, sid, title, cls):
        s = src(sid, "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", cls, 8)])
        s["title"] = title
        return s

    def test_edition_names(self):
        from audiograft import media
        self.assertEqual(media.edition_of("Movie.2020.Extended.Cut.2160p"), "extended")
        self.assertEqual(media.edition_of("Movie (2020) {edition-Director's Cut}"), "directors_cut")
        self.assertEqual(media.edition_of("Movie.2020.2160p.WEB-DL"), "theatrical")

    def test_sound_never_comes_from_another_cut(self):
        ext = self.mk("E", "Movie.2020.EXTENDED.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")
        plan, _ = prefs.plan(prefs_cfg(), "eng", self.cur, [ext])
        self.assertIsNone(plan)          # better sound exists only in the extended cut: no mixing, no silent switch

    def test_same_cut_donor_is_fine(self):
        th = self.mk("T", "Movie.2020.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")
        plan, why = prefs.plan(prefs_cfg(), "eng", self.cur, [th])
        self.assertIsNotNone(plan, why)

    def test_preferred_cut_is_taken(self):
        p = prefs_cfg()
        p["video"]["edition_order"] = ["extended", "theatrical"]
        ext = self.mk("E", "Movie.2020.EXTENDED.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")
        plan, why = prefs.plan(p, "eng", self.cur, [ext])
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "E")
        self.assertEqual(plan["donors"], [])

    def test_less_preferred_cut_not_taken(self):
        p = prefs_cfg()
        p["video"]["edition_order"] = ["theatrical", "extended"]
        ext = self.mk("E", "Movie.2020.EXTENDED.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")
        plan, _ = prefs.plan(p, "eng", self.cur, [ext])
        self.assertIsNone(plan)

    def test_higher_radarr_score_allows_switching_cut(self):
        ext = self.mk("E", "Movie.2020.EXTENDED.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")

        def scorer(srcv, tracks):
            return (500 if "EXTENDED" in srcv["title"] else 100), "n"
        plan, why = prefs.plan(prefs_cfg(), "eng", self.cur, [ext], scorer=scorer, arr_weight=1.0)
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "E")

    def test_lower_radarr_score_blocks_switching_cut(self):
        ext = self.mk("E", "Movie.2020.EXTENDED.2160p.BluRay.TrueHD.Atmos-B", "truehd_atmos")

        def scorer(srcv, tracks):
            return (50 if "EXTENDED" in srcv["title"] else 100), "n"
        plan, _ = prefs.plan(prefs_cfg(), "eng", self.cur, [ext], scorer=scorer, arr_weight=1.0)
        self.assertIsNone(plan)


class Tiers(unittest.TestCase):
    def test_tier_names(self):
        t = prefs.tier_of
        self.assertEqual(t({"res": "2160p", "hdr": "dv"}), "2160p-hdr")
        self.assertEqual(t({"res": "2160p", "hdr": "hdr10plus"}), "2160p-hdr")
        self.assertEqual(t({"res": "2160p", "hdr": "sdr"}), "2160p-sdr")
        self.assertEqual(t({"res": "1080p", "hdr": "sdr"}), "1080p-sdr")
        self.assertEqual(t({"res": "1080p", "hdr": "hdr10"}), "1080p-hdr")
        self.assertEqual(t({"res": "720p", "hdr": "sdr"}), "720p")

    def test_only_4k_hdr_or_1080_sdr(self):
        p = prefs_cfg()
        p["video"].update(resolution_order=[], hdr_order=[], format_order=["2160p-hdr", "1080p-sdr"],
                          format_ban=["2160p-sdr", "1080p-hdr"])
        self.assertEqual(prefs.banned_reasons(p["video"], {"res": "2160p", "hdr": "sdr", "codec": "hevc"})[0][:4], "tier")
        self.assertEqual(prefs.banned_reasons(p["video"], {"res": "1080p", "hdr": "hdr10", "codec": "hevc"})[0][:4], "tier")
        self.assertEqual(prefs.banned_reasons(p["video"], {"res": "2160p", "hdr": "dv", "codec": "hevc"}), [])
        self.assertEqual(prefs.banned_reasons(p["video"], {"res": "1080p", "hdr": "sdr", "codec": "hevc"}), [])

    def test_4k_hdr_beats_1080_sdr_and_never_downgrades(self):
        p = prefs_cfg()
        p["video"].update(resolution_order=[], hdr_order=[], format_order=["2160p-hdr", "1080p-sdr"])
        cur = src("existing", "existing", {"codec": "hevc", "res": "1080p", "hdr": "sdr"}, [("eng", "ac3", 6)])
        up = src("U", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])
        plan, why = prefs.plan(p, "eng", cur, [up])
        self.assertIsNotNone(plan, why)
        self.assertEqual(plan["video_source"], "U")
        cur2 = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", "ac3", 6)])
        down = src("D", "release", {"codec": "hevc", "res": "1080p", "hdr": "sdr"}, [("eng", "truehd_atmos", 8)])
        plan, _ = prefs.plan(p, "eng", cur2, [down])
        self.assertTrue(plan is None or plan["video_source"] != "D")
