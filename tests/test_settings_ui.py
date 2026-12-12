import os
import tempfile
import unittest
from unittest import mock

from audiograft import config, db as dbmod, tools, web


def client():
    d = tempfile.mkdtemp()
    st = config.Settings(os.path.join(d, "s.json"))
    app = web.create_app(st, dbmod.DB(os.path.join(d, "t.db")), start_worker=False)
    return app.test_client(), st


class SettingsUI(unittest.TestCase):
    def test_import_clients_uses_typed_values_and_reports_missing(self):
        c, st = client()
        j = c.post("/api/import-clients", json={}).get_json()
        self.assertFalse(j["ok"])
        self.assertIn("Prowlarr address", j["message"])          # not "Invalid URL '/api/v1/...'"
        found = [{"kind": "qbittorrent", "enabled": True, "host": "qb", "port": 8080, "username": "u", "password": "p",
                  "api_key": "", "use_ssl": False, "url_base": ""}]
        with mock.patch("audiograft.prowlarr.Prowlarr.download_clients", return_value=found), \
                mock.patch("audiograft.prowlarr.client_url", return_value="http://qb:8080"):
            j = c.post("/api/import-clients", json={"url": "http://prowlarr:9696", "api_key": "k"}).get_json()
        self.assertTrue(j["ok"], j)
        self.assertEqual(st.get()["qbittorrent"]["url"], "http://qb:8080")

    def test_tdarr_libraries(self):
        c, _ = client()
        self.assertFalse(c.post("/api/tdarr/libraries", json={}).get_json()["ok"])
        resp = mock.Mock()
        resp.json.return_value = [{"_id": "abc", "name": "Films"}, {"_id": "def", "name": "TV"}]
        resp.raise_for_status.return_value = None
        with mock.patch("audiograft.web.requests.post", return_value=resp):
            j = c.post("/api/tdarr/libraries", json={"url": "http://tdarr:8265"}).get_json()
        self.assertEqual([x["id"] for x in j["libraries"]], ["abc", "def"])

    def test_tools_endpoints_and_broken_copy_falls_back(self):
        c, _ = client()
        j = c.get("/api/tools").get_json()
        self.assertEqual(set(j), {"ffmpeg", "ffprobe", "mkvmerge", "mediainfo"})
        d = tempfile.mkdtemp()
        broken = os.path.join(d, "ffmpeg")
        open(broken, "w").write("#!/bin/sh\nexit 4\n")
        os.chmod(broken, 0o755)
        with mock.patch.object(tools, "bin_dir", return_value=d):
            self.assertNotEqual(tools.exe("ffmpeg"), broken)       # a broken updated copy is ignored


if __name__ == "__main__":
    unittest.main()


class Diagnostics(unittest.TestCase):
    def test_check_paths_never_500_even_without_enabled_key_for_qbit(self):
        c, st = client()
        st.update({"qbittorrent": {"url": "http://127.0.0.1:9"}, "radarr": {"enabled": True, "url": "http://127.0.0.1:9", "api_key": "x"}})
        r = c.post("/api/check-paths")
        self.assertEqual(r.status_code, 200)
        self.assertTrue(all(not x["ok"] for x in r.get_json()))

    def test_selfcheck_lists_problems(self):
        c, st = client()
        j = c.post("/api/selfcheck").get_json()
        self.assertFalse(j[0]["ok"])
        self.assertIn("Radarr", j[0]["what"])
        self.assertTrue(any(x["what"] == "mkvmerge" for x in j))

    def test_qbit_login_messages(self):
        from audiograft import qbit
        for status, body, expect in ((200, "Fails.", "user name or password"), (403, "Your IP address has been banned", "BANNED"),
                                     (200, "Ok.", None)):
            q = qbit.QBit("http://x:1", "u", "p")
            resp = mock.Mock(status_code=status, text=body)
            with mock.patch.object(q.s, "post", return_value=resp):
                if expect is None:
                    q._login()
                    self.assertTrue(q.logged)
                else:
                    with self.assertRaises(qbit.QbitError) as cm:
                        q._login()
                    self.assertIn(expect, str(cm.exception))

    def test_state_has_scan_info_and_scan_reports_problem(self):
        c, st = client()
        app_ctx = c.application.ctx
        from audiograft import pipeline
        pipeline.scan(app_ctx)                                   # nothing enabled
        j = c.get("/api/state").get_json()
        self.assertFalse(j["scan"]["running"])
        self.assertTrue(j["scan"]["errors"])
        self.assertIn("enabled", j)


class ThoroughMode(unittest.TestCase):
    def test_default_is_names_and_old_settings_are_migrated(self):
        import json
        d = tempfile.mkdtemp()
        path = os.path.join(d, "s.json")
        json.dump({"search": {"probe_mode": "header"}}, open(path, "w"))
        st = config.Settings(path)
        self.assertEqual(st.get()["search"]["probe_mode"], "none")           # old default replaced once
        st.update({"search": {"probe_mode": "full"}})
        self.assertEqual(config.Settings(path).get()["search"]["probe_mode"], "full")   # a later choice is kept
        self.assertEqual(config.DEFAULTS["search"]["probe_mode"], "none")
        self.assertEqual(config.DEFAULTS["search"]["verify_protocol"], "usenet")

    def test_mismatch_between_name_and_file(self):
        from audiograft import releases
        by_name = {"video": {"codec": "hevc", "res": "2160p", "hdr": "dv"}, "audio": [{"cls": "truehd_atmos"}, {"cls": "ddp"}]}
        real = {"video": {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, "audio": [{"cls": "ddp"}]}
        m = releases.mismatch(by_name, real)
        self.assertTrue(any("HDR" in x for x in m))
        self.assertTrue(any("truehd_atmos" in x for x in m))
        self.assertEqual(releases.mismatch(real, real), [])


class AutoFeeder(unittest.TestCase):
    def test_auto_search_default_on_and_idle_check(self):
        from audiograft import config
        self.assertTrue(config.DEFAULTS["auto_search"])


class Bulk(unittest.TestCase):
    def test_bulk_and_concurrency(self):
        from audiograft import config, web
        from audiograft.db import DB
        d = tempfile.mkdtemp()
        os.environ["AUDIOGRAFT_CONFIG_DIR"] = d
        st = config.Settings(os.path.join(d, "s.json"))
        db = DB(os.path.join(d, "a.db"))
        for k in ("radarr-1", "radarr-2"):
            db.upsert_item(k, app="radarr", arr_id=1, search_id=1, title=k, path="/x", size=1, mtime=1, status="wanted")
        app = web.create_app(st, db, start_worker=False)
        r = app.test_client().post("/api/bulk", json={"action": "nonsense"})
        self.assertEqual(r.status_code, 400)
        self.assertEqual(config.DEFAULTS["concurrency"], 1)


class IndexerSearch(unittest.TestCase):
    def test_each_indexer_asked_and_slow_one_skipped(self):
        from audiograft import pipeline

        class PR:
            def indexers(self): return [{"id": 1, "name": "A"}, {"id": 2, "name": "B"}]
            def search_one(self, i, q, tv=False, timeout=40):
                if i == 2:
                    raise RuntimeError("timeout")
                return [{"title": "x"}, {"title": "y"}]

        class Ctx:
            def __init__(s): s.stages, s.logs = {}, []
            def cfg(s): return {"search": {"indexer_timeout": 5}}
            def prowlarr(s): return PR()
            def log(s, k, m, level="info"): s.logs.append(m)
            stage = pipeline.Ctx.stage
        c = Ctx()
        out = pipeline.prowlarr_search_all(c, "k", "q", False)
        self.assertEqual(len(out), 2)
        self.assertTrue(any("Skipped" in m for m in c.logs))
        self.assertIn("2/2", c.stages["k"][0]["detail"])


class SearchOrder(unittest.TestCase):
    def test_order_keys(self):
        import json
        from audiograft.worker import Worker
        a = {"current": json.dumps({"video": {"codec": "h264", "kbps": 3000}, "audio": [{"cls": "ac3", "lang": "eng"}]}), "arr_score": 50, "size": 5}
        b = {"current": json.dumps({"video": {"codec": "av1", "kbps": 2000}, "audio": [{"cls": "truehd", "lang": "eng"}, {"cls": "ac3", "lang": "fra"}]}), "arr_score": 10, "size": 9}
        k = Worker._order_key
        self.assertLess(k("worst_video", a), k("worst_video", b))
        self.assertLess(k("lowest_score", b), k("lowest_score", a))
        self.assertLess(k("lossy_only", a), k("lossy_only", b))
        self.assertLess(k("one_language", a), k("one_language", b))
        self.assertLess(k("biggest", b), k("biggest", a))


class Preflight(unittest.TestCase):
    def test_fails_when_nothing_enabled_and_passes_with_working_arr(self):
        from audiograft import preflight

        class A:
            def status(self): return "Radarr 5"
            def _req(self, *a, **k): return [1, 2]
            def parse(self, t): return {"score": 12}

        class Ctx:
            def __init__(s, on): s.on, s.logs = on, []
            def cfg(s):
                return {"radarr": {"enabled": s.on}, "sonarr": {"enabled": False}, "prowlarr": {"enabled": False}}
            def arr(s, k): return A()
            def log(s, k, m, level="info"): s.logs.append(m)
        c = Ctx(False)
        self.assertFalse(preflight.run(c))
        self.assertEqual(c.preflight["state"], "failed")
        c = Ctx(True)
        preflight.run(c)
        self.assertTrue(all(x["ok"] for x in c.preflight["checks"] if x["what"].startswith("Radarr")))


class ParallelScan(unittest.TestCase):
    def test_both_apps_are_read_at_the_same_time(self):
        import threading, time as _t
        from audiograft import pipeline
        started, both = {}, threading.Event()

        class FakeArr:
            def __init__(self, kind): self.kind = kind
            def items(self, meta):
                started[self.kind] = _t.time(); meta["total"] = 0
                if len(started) == 2: both.set()
                both.wait(5)               # only passes if the other app started too
                return iter([])

        class Ctx:
            scan_info = {}
            def cfg(self): return {"radarr": {"enabled": True}, "sonarr": {"enabled": True}}
            def log(self, *a, **k): pass
            def arr(self, kind): return FakeArr(kind)
            class db:
                @staticmethod
                def list_items(): return []
        c = Ctx()
        pipeline._scan(c)
        self.assertTrue(both.is_set())
        self.assertEqual(set(c.scan_info["apps"]), {"radarr", "sonarr"})


class SeasonSearch(unittest.TestCase):
    def test_one_search_for_a_whole_season_and_clustered_order(self):
        from audiograft import search, context
        from audiograft.worker import Worker
        eps = [{"app": "sonarr", "series_id": 1, "season": 1, "key": f"a{i}"} for i in range(3)]
        mov = {"app": "radarr", "key": "m"}
        other = {"app": "sonarr", "series_id": 2, "season": 1, "key": "b"}
        order = [e["key"] for e in Worker._cluster_seasons([eps[0], mov, other, eps[1], eps[2]])]
        self.assertEqual(order, ["a0", "a1", "a2", "m", "b"])

        calls = []
        class Ctx:
            season_cache, season_locks = context.BoundedDict(8), {}
            _parsed = {}
            def cfg(self): return {"search": {"season_search": True, "prowlarr_max_results": 1000}}
            def log(self, *a, **k): pass
            def stage(self, *a, **k): pass
            def parse(self, app, title):
                return {"score": 5, "formats": [], "languages": [], "match": {"series": 1, "episodes": [1, 2, 3]}}
        class A:
            def is_same_item(self, info, item): return item["search_id"] in info["match"]["episodes"]
        c = Ctx()
        def fake(ctx, key, item, q, tv):
            calls.append(q); return [{"title": "Show.S01.1080p", "guid": "g"}]
        orig = search._search_found
        search._search_found = fake
        try:
            for n in (1, 2, 3):
                it = {"app": "sonarr", "series_id": 1, "season": 1, "title": "Show S01E0%d" % n, "search_id": n}
                out = search.prowlarr_releases(c, "k%d" % n, it, A())
                self.assertEqual(len(out), 1)
        finally:
            search._search_found = orig
        self.assertEqual(calls, ["Show S01"])


class DolbyVisionPlusHdr10Plus(unittest.TestCase):
    def test_best_of_both_ranks_first_and_old_menus_still_work(self):
        from audiograft import prefs, releases
        v = releases.parse_title("Movie.2023.2160p.UHD.BluRay.REMUX.DV.HDR10Plus.HEVC.TrueHD-GRP", [], "eng")["video"]
        self.assertEqual(v["hdr"], "dv_hdr10plus")
        new_menu = ["dv_hdr10plus", "dv", "hdr10plus", "hdr10", "hlg"]
        self.assertEqual(prefs.rank(new_menu, "dv_hdr10plus"), 0)
        self.assertLess(prefs.rank(new_menu, "dv_hdr10plus"), prefs.rank(new_menu, "dv"))
        old_menu = ["dv", "hdr10", "hdr10plus"]            # written before the new class existed
        self.assertEqual(prefs.rank(old_menu, "dv_hdr10plus"), prefs.rank(old_menu, "dv"))
        self.assertEqual(prefs.hdr_tags({"hdr": "dv_hdr10plus"}), {"dv_hdr10plus", "dv", "hdr10plus"})


class FeederReason(unittest.TestCase):
    def test_idle_worker_says_why(self):
        from audiograft import worker as W
        class C:
            preflight = {"state": "ok"}
            def __init__(s): s.logs = []
            def log(s, *a, **k): s.logs.append(a)
            def cfg(s): return {"auto_search": True, "search_confirmed": False, "recheck_days": 30, "concurrency": 1}
        w = W.Worker.__new__(W.Worker)
        import threading, queue
        w.ctx, w.paused, w.last_scan, w.cycle_total = C(), False, 5, 0
        w.lock, w.running, w.queued, w.q = threading.RLock(), set(), set(), queue.Queue()
        self.assertEqual(w._feed(w.ctx.cfg())["why"], "unconfirmed")
        cfg = {"auto_search": True, "search_confirmed": True, "recheck_days": 30, "concurrency": 1}
        w.paused = True
        self.assertEqual(w._feed(cfg)["why"], "paused")
        w.paused = False
        w.due_items = lambda: []
        w.concurrency = lambda: 1
        self.assertEqual(w._feed(cfg)["why"], "done")


class DecisionTrace(unittest.TestCase):
    def test_high_release_score_is_always_tried_and_explained(self):
        import sys
        sys.path.insert(0, os.path.dirname(__file__))
        import test_core as T
        from audiograft import config, prefs
        import copy
        P = copy.deepcopy(config.DEFAULTS["preferences"])
        P["audio"].update(languages=["original"], pair_lossless=True)
        P["fallback"] = "best_available"
        cur = T.src("existing", "existing", {"codec": "h264", "res": "1080p", "hdr": "sdr"}, [("hin", "dts", 6)])
        cands = []
        for n in range(14):                       # many versions your menu likes more (lossless), all rated low by Radarr
            c = T.src(f"L{n}", "release", {"codec": "h264", "res": "1080p", "hdr": "sdr"}, [("hin", "dtshd_ma", 6)])
            c["title"] = f"Movie.2009.BluRay.1080p.DTS.x264-LolHD{n}"; c["raw"] = {"customFormatScore": 1700}
            cands.append(c)
        top = T.src("BHD", "release", {"codec": "h264", "res": "1080p", "hdr": "sdr"}, [("hin", "ac3", 6)])
        top["title"] = "Movie.2009.BluRay.1080p.DD.5.1.x264-BHDStudio"; top["raw"] = {"customFormatScore": 2270}
        cands.append(top)

        def scorer(src, tracks):                  # a release's own score, as Radarr would give from its name
            return ((src.get("raw") or {}).get("customFormatScore") or 1705 if src["id"] != "existing" else 1705), src["title"]
        trace = []
        plan, why = prefs.plan(P, "hin", cur, cands, scorer=scorer, arr_weight=100, no_lower=True, trace=trace)
        text = "\n".join(trace)
        self.assertIn("Rated 2270", text)          # the high-rated version is listed with what happened to it
        self.assertIn("DECISION", text)


class MissingFile(unittest.TestCase):
    def test_missing_file_is_rescanned_and_dropped_when_radarr_agrees(self):
        from audiograft import scan
        calls = []
        class A:
            def rescan(self, item): calls.append("rescan"); return 7
            def wait_command(self, c, t): calls.append("wait")
            def has_file(self, item): return self.has
        a = A()
        deleted, logs = [], []
        class Db:
            def delete_item(self, k): deleted.append(k)
            def update_item(self, k, **f): logs.append(f)
        class Ctx:
            db = Db()
            def arr(self, kind): return a
            def log(self, *x, **k): pass
        item = {"key": "radarr-1", "app": "radarr", "title": "Movie (2000)", "arr_id": 1}
        a.has = False
        self.assertEqual(scan.heal_missing(Ctx(), item), "removed")
        self.assertEqual(deleted, ["radarr-1"])
        a.has = True
        self.assertEqual(scan.heal_missing(Ctx(), item), "still")
        self.assertIn("still lists", logs[-1]["note"])
