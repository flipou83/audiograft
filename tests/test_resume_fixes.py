"""Version ah: resume after a restart, the download overview, and the "To fix" buttons."""
import copy
import json
import os
import queue
import tempfile
import threading
import time
import unittest
from unittest import mock

from audiograft import config, downloads, fixes, media, prefs, process, web
from audiograft import db as dbmod
from audiograft.context import Ctx
from audiograft.media import AudioTrack
from audiograft.worker import Worker


def make_db():
    return dbmod.DB(os.path.join(tempfile.mkdtemp(), "t.db"))


def bare_worker(db, resume_jobs=()):
    """A Worker without threads (like the other tests do): only what the methods under test use."""
    w = Worker.__new__(Worker)
    cfg = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json"))
    w.ctx = Ctx(cfg, db)
    w.q, w.q2 = queue.Queue(), queue.Queue()
    w.lock, w.queued, w.running = threading.Lock(), set(), set()
    w.resume_jobs, w.resumed = list(resume_jobs), not resume_jobs
    w.startup_swept = threading.Event()
    w.last_scan = 0.0
    return w


class JobJournal(unittest.TestCase):
    def test_submit_writes_the_job_and_the_end_erases_it(self):
        db = make_db()
        db.upsert_item("radarr-1", app="radarr", title="A", status="wanted", path="/x")
        w = bare_worker(db)
        w.submit("process", "radarr-1")
        self.assertEqual([(j["kind"], j["item_key"]) for j in db.jobs_open()], [("process", "radarr-1")])
        w._job("process", "radarr-1", None)
        self.assertEqual(db.jobs_open(), [])

    def test_asking_twice_keeps_the_place_in_line(self):
        db = make_db()
        db.job_add("process", "a"); db.job_add("process", "b"); db.job_add("process", "a")
        self.assertEqual([j["item_key"] for j in db.jobs_open()], ["a", "b"])

    def test_running_jobs_come_back_first(self):
        db = make_db()
        db.job_add("process", "a"); db.job_add("process", "b"); db.job_state("process", "b", "running")
        self.assertEqual([j["item_key"] for j in db.jobs_open()], ["b", "a"])

    def test_restart_keeps_resumable_files_in_line_and_frees_the_others(self):
        db = make_db()
        for k, st in (("radarr-1", "running"), ("radarr-2", "queued"), ("radarr-3", "running")):
            db.upsert_item(k, app="radarr", title=k, status=st, step="Downloading", progress=40, path="/x")
        db.job_add("process", "radarr-1"); db.job_state("process", "radarr-1", "running")
        db.job_add("process", "radarr-2")                                  # radarr-3 has no job written down
        jobs = db.reset_stale()
        self.assertEqual({j["item_key"] for j in jobs}, {"radarr-1", "radarr-2"})
        self.assertEqual(db.get_item("radarr-1")["status"], "queued")
        self.assertEqual(db.get_item("radarr-1")["step"], "Downloading")      # kept for the summary
        self.assertEqual(db.get_item("radarr-3")["status"], "wanted")

    def test_pause_and_priorities_survive(self):
        db = make_db()
        w = bare_worker(db)
        w.pinned = ["radarr-9"]
        w.paused = True
        self.assertEqual(db.kv_get("pinned"), ["radarr-9"])
        self.assertTrue(db.kv_get("paused"))
        w.paused = False
        self.assertFalse(db.kv_get("paused"))


class Resume(unittest.TestCase):
    def _setup(self):
        db = make_db()
        db.upsert_item("radarr-1", app="radarr", title="A Prophet", status="running", step="Downloading (torrent)", progress=65, path="/x")
        db.upsert_item("radarr-2", app="radarr", title="Peaky", status="queued", path="/y")
        db.upsert_item("radarr-4", app="radarr", title="Gone", status="wanted", path="/z")
        db.job_add("process", "radarr-1"); db.job_state("process", "radarr-1", "running")
        db.job_add("process", "radarr-2")
        db.job_add("process", "radarr-9")                                  # this file left the library
        db.job_add("finalize", "radarr-4")                                 # a replacement with no plan: nothing to apply
        db.dl_add("qbit", "H1", "radarr-1", "t", 38.0, "guid-1")
        jobs = db.reset_stale()
        return db, bare_worker(db, jobs)

    def test_waits_until_checks_inventory_and_repair_are_done(self):
        db, w = self._setup()
        self.assertFalse(w._ready_to_resume())
        w.startup_swept.set(); w.last_scan = time.time(); w.ctx.preflight["state"] = "ok"
        self.assertTrue(w._ready_to_resume())
        w.ctx.preflight["state"] = "failed"
        self.assertFalse(w._ready_to_resume())

    def test_resumes_in_order_and_writes_a_summary(self):
        db, w = self._setup()
        w._resume()
        self.assertEqual([t for t in list(w.q.queue)], [("process", "radarr-1"), ("process", "radarr-2")])
        self.assertEqual(db.jobs_open().__len__(), 2)                      # the two impossible jobs were dropped
        r = w.ctx.resume
        self.assertEqual((r["searches"], r["replacements"], r["downloads"]), (2, 0, 1))
        self.assertEqual(r["items"][0]["was"], "Downloading (torrent)")
        self.assertEqual(r["items"][0]["pct"], 65)
        ev = [h["event"] for h in db.recent_history(20)]
        self.assertIn("resume", ev)
        self.assertTrue(w.resumed)
        w._resume()                                                        # never twice
        self.assertEqual(w.q.qsize(), 2)


class PickUpTheDownload(unittest.TestCase):
    def setUp(self):
        self.db = make_db()
        downloads.attach(self.db)
        self.addCleanup(downloads.attach, None)
        self.cfg = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()

    def test_nothing_written_down_means_a_new_download(self):
        self.assertIsNone(downloads.reattach(self.cfg, {"key": "radarr-1"}, "g"))

    def test_usenet_job_still_there_is_picked_up(self):
        self.db.dl_add("sab", "NZO1", "radarr-1", "t", 9.0, "g")
        fake = mock.Mock(); fake.status.return_value = {"state": "downloading", "progress": 0.4, "path": None, "msg": ""}
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            self.assertEqual(downloads.reattach(self.cfg, {"key": "radarr-1"}, "g"), {"client": "sab", "id": "NZO1"})

    def test_job_the_client_forgot_is_not(self):
        self.db.dl_add("sab", "NZO1", "radarr-1", "t", 9.0, "g")
        fake = mock.Mock(); fake.status.return_value = {"state": "gone", "progress": 0, "path": None, "msg": ""}
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            self.assertIsNone(downloads.reattach(self.cfg, {"key": "radarr-1"}, "g"))

    def test_other_release_or_other_file_or_released_download_is_not(self):
        self.db.dl_add("sab", "NZO1", "radarr-1", "t", 9.0, "g")
        fake = mock.Mock(); fake.status.return_value = {"state": "completed", "progress": 1, "path": "/d", "msg": ""}
        with mock.patch.object(downloads, "sab_client", return_value=fake):
            self.assertIsNone(downloads.reattach(self.cfg, {"key": "radarr-1"}, "other"))
            self.assertIsNone(downloads.reattach(self.cfg, {"key": "radarr-2"}, "g"))
            self.db.dl_release("sab", "NZO1")
            self.assertIsNone(downloads.reattach(self.cfg, {"key": "radarr-1"}, "g"))

    def test_torrent_is_picked_up_with_its_file(self):
        self.db.dl_add("qbit", "H1", "radarr-1", "t", 9.0, "g")
        q = mock.Mock(); q.one.return_value = {"hash": "H1"}
        q.files.return_value = [{"index": 0, "name": "Movie.mkv", "size": 10, "progress": 0.5}]
        with mock.patch.object(downloads, "qbit_client", return_value=q):
            h = downloads.reattach(self.cfg, {"key": "radarr-1", "app": "radarr"}, "g")
        self.assertEqual((h["client"], h["id"], h["file"]["index"]), ("qbit", "H1", 0))

    def test_download_source_uses_the_picked_up_download_and_never_starts_another(self):
        ctx = mock.Mock(); ctx.cfg.return_value = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cand = {"id": "g", "title": "Rel", "size_gb": 9.0, "raw": {"protocol": "usenet"}}
        mi = mock.Mock(audio=[], video={}, size=1, duration=1.0)
        with mock.patch.object(downloads, "reattach", return_value={"client": "sab", "id": "N"}), \
                mock.patch.object(downloads, "wait_done", return_value="/d/x.mkv") as wd, \
                mock.patch.object(downloads, "start") as st, \
                mock.patch.object(process.media, "probe", return_value=mi), \
                mock.patch.object(process, "source_from_media", return_value={"id": "g"}):
            out = process.download_source(ctx, "radarr-1", {"key": "radarr-1"}, cand, None)
        st.assert_not_called()
        self.assertEqual(out["handle"], {"client": "sab", "id": "N"})
        self.assertTrue(wd.called)

    def test_picked_up_download_that_cannot_be_used_is_replaced_by_a_new_one(self):
        ctx = mock.Mock(); ctx.cfg.return_value = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cand = {"id": "g", "title": "Rel", "size_gb": 9.0, "raw": {"protocol": "usenet"}}
        mi = mock.Mock(audio=[], video={}, size=1, duration=1.0)
        waits = [downloads.DownloadError("no video file in the download"), "/d/new.mkv"]

        def wd(*a, **k):
            r = waits.pop(0)
            if isinstance(r, Exception):
                raise r
            return r
        with mock.patch.object(downloads, "reattach", return_value={"client": "sab", "id": "OLD"}), \
                mock.patch.object(downloads, "wait_done", side_effect=wd), \
                mock.patch.object(downloads, "delete") as de, \
                mock.patch.object(downloads, "ensure_space"), \
                mock.patch.object(downloads, "start", return_value={"client": "sab", "id": "NEW"}) as st, \
                mock.patch.object(process.media, "probe", return_value=mi), \
                mock.patch.object(process, "source_from_media", return_value={"id": "g"}):
            out = process.download_source(ctx, "radarr-1", {"key": "radarr-1"}, cand, None)
        de.assert_called_with(mock.ANY, [{"client": "sab", "id": "OLD"}], mock.ANY)
        self.assertEqual(st.call_args.kwargs.get("guid"), "g")           # the new one is written down with its release id
        self.assertEqual(out["handle"]["id"], "NEW")


class DownloadOverview(unittest.TestCase):
    def test_says_what_each_version_brings_and_where_we_are(self):
        def tr(lang, cls, ch):
            return AudioTrack(lang=lang, cls=cls, channels=ch)
        cands = [{"id": "A", "title": "Movie.2160p.HEVC.DV", "size_gb": 9.6, "raw": {"protocol": "usenet"},
                  "video": {"codec": "hevc", "res": "2160p", "hdr": "dv"}, "tracks": [tr("eng", "ddp", 6)]},
                 {"id": "B", "title": "Movie.Remux", "size_gb": 38.0, "raw": {"protocol": "torrent"}, "video": {},
                  "tracks": [tr("eng", "dtshd_ma", 8), tr("fra", "ac3", 6)]},
                 {"id": "C", "title": "Third", "size_gb": 2.0, "raw": {}, "video": {}, "tracks": [tr("deu", "ac3", 6)]}]
        plan = {"video_source": "A", "donors": [{"source": "B", "tracks": [0]}, {"source": "C", "tracks": [0]}]}
        ov = process.dl_overview(plan, cands, real={"A": object()}, running="B")
        self.assertEqual([(o["guid"], o["state"]) for o in ov], [("A", "done"), ("B", "run"), ("C", "wait")])
        self.assertEqual(ov[0]["gives"], [{"video": {"codec": "hevc", "res": "2160p", "hdr": "dv"}}])
        self.assertEqual(ov[1]["gives"], [{"audio": {"lang": "eng", "cls": "dtshd_ma", "ch": 8}}])
        self.assertEqual(ov[1]["gb"], 38.0)

    def test_current_file_is_never_listed(self):
        plan = {"video_source": "existing", "donors": [{"source": "B", "tracks": [0]}]}
        cands = [{"id": "B", "title": "x", "size_gb": 1, "raw": {}, "video": {}, "tracks": [AudioTrack(lang="eng", cls="truehd", channels=8)]}]
        ctx = mock.Mock(); ctx.dlplan = {}
        process.publish_dl(ctx, "k", plan, cands, {}, running="B")
        self.assertEqual(ctx.dlplan["k"]["total"], 1)
        process._dl_pct(ctx, "k", "B", 65.4)
        self.assertEqual(ctx.dlplan["k"]["items"][0]["pct"], 65.4)


class ToFix(unittest.TestCase):
    def kind(self, status, note):
        return fixes.classify({"status": status, "note": note})["kind"]

    def test_families(self):
        self.assertEqual(self.kind("failed", "file not found - check path mapping"), "path")
        self.assertEqual(self.kind("no_source", "could not start the download: Connection refused"), "network")
        self.assertEqual(self.kind("no_source", "not enough disk space on the download drive (3 GB free, 40 GB needed)"), "space")
        self.assertEqual(self.kind("no_source", "15 downloads failed in a row: check SABnzbd / qBittorrent / your indexers"), "clients")
        self.assertEqual(self.kind("no_source", "the file changed since the plan was made - search again"), "changed")
        self.assertEqual(self.kind("no_source", "the new file would be rated 10 by Radarr, lower than the current 20: nothing was changed"), "score")
        self.assertEqual(self.kind("no_source", "no suitable version found after several attempts"), "nothing")
        self.assertEqual(self.kind("skipped", "only .mkv files are supported"), "unsupported")
        self.assertEqual(self.kind("failed", "KeyError: 'x'"), "error")

    def test_other_files_have_no_problem(self):
        self.assertIsNone(fixes.classify({"status": "wanted", "note": ""}))

    def test_every_kind_has_buttons_and_the_page_knows_them(self):
        html = open(os.path.join(os.path.dirname(web.__file__), "static", "index.html"), encoding="utf-8").read()
        for kind, acts in fixes.ACTIONS.items():
            self.assertIn(f"{kind}:'", html, kind)                       # explained on the page
            for a in acts:
                self.assertIn(f"{a}:['", html, a)                        # button label known

    def test_next_try_backs_off_and_gives_up(self):
        it = {"status": "failed", "note": "Connection refused", "updated": 1000.0, "fail_count": 0}
        self.assertEqual(fixes.next_try(it, 5000), 1000 + 600)
        it["fail_count"] = 2
        self.assertEqual(fixes.next_try(it, 5000), 1000 + 600 * 4)
        it["fail_count"] = fixes.MAX_AUTO
        self.assertIsNone(fixes.next_try(it, 5000))
        self.assertIsNone(fixes.next_try({"status": "no_source", "note": "no suitable version found", "updated": 1}, 5000))


class AutoRetry(unittest.TestCase):
    def _worker(self):
        db = make_db()
        w = bare_worker(db)
        w.paused, w.last_scan = False, time.time()
        w.ctx.preflight["state"] = "ok"
        w.ctx.settings.update({"auto_search": True, "search_confirmed": True})
        return db, w

    def test_old_recoverable_problem_is_tried_again_once_per_wait(self):
        db, w = self._worker()
        db.upsert_item("radarr-1", app="radarr", title="A", status="no_source", path="/x", note="could not start the download: timed out")
        db.x("UPDATE items SET updated=? WHERE key='radarr-1'", (time.time() - 3600,))
        w._auto_retry(w.ctx.cfg())
        self.assertEqual(w.q.qsize(), 1)
        self.assertEqual(db.get_item("radarr-1")["fail_count"], 1)
        self.assertIn("auto_retry", [h["event"] for h in db.history("radarr-1")])

    def test_recent_problem_and_nothing_found_are_left_alone(self):
        db, w = self._worker()
        db.upsert_item("radarr-1", app="radarr", title="A", status="no_source", path="/x", note="connection refused")
        db.upsert_item("radarr-2", app="radarr", title="B", status="no_source", path="/y", note="no suitable version found")
        db.x("UPDATE items SET updated=? WHERE key='radarr-2'", (time.time() - 99999,))
        w._auto_retry(w.ctx.cfg())
        self.assertEqual(w.q.qsize(), 0)

    def test_nothing_when_paused_or_checks_failed(self):
        db, w = self._worker()
        db.upsert_item("radarr-1", app="radarr", title="A", status="failed", path="/x", note="connection refused")
        db.x("UPDATE items SET updated=?", (time.time() - 99999,))
        w.paused = True
        w._auto_retry(w.ctx.cfg())
        w.paused = False; w.ctx.preflight["state"] = "failed"
        w._auto_retry(w.ctx.cfg())
        self.assertEqual(w.q.qsize(), 0)


class FixRoute(unittest.TestCase):
    def setUp(self):
        d = tempfile.mkdtemp()
        st = config.Settings(os.path.join(d, "s.json"))
        self.db = dbmod.DB(os.path.join(d, "t.db"))
        patcher = mock.patch.object(web, "Worker")             # a pretend worker: we only look at what the route asks of it
        self.W = patcher.start().return_value
        self.W.status.return_value = {}
        self.addCleanup(patcher.stop)
        self.app = web.create_app(st, self.db, start_worker=True)
        self.c = self.app.test_client()
        self.db.upsert_item("radarr-1", app="radarr", title="A", status="no_source", path="/x", note="no suitable version found", fail_count=2)
        self.db.upsert_item("radarr-2", app="radarr", title="B", status="no_source", path="/y", note="no suitable version found")
        self.db.upsert_item("radarr-3", app="radarr", title="C", status="failed", path="/z", note="boom")
        self.db.add_attempt("radarr-1", "g1", "t", "failed", "x")
        self.db.save_release("radarr-1", {"guid": "g1", "title": "R", "indexer": "i", "protocol": "usenet", "size": 1, "seeders": 0})
        self.db.mark_release("radarr-1", "g1", "failed")

    def test_unknown_action_is_refused(self):
        self.assertEqual(self.c.post("/api/fix", json={"action": "rm -rf", "key": "radarr-1"}).status_code, 400)

    def test_ignore_one_file(self):
        r = self.c.post("/api/fix", json={"action": "ignore", "key": "radarr-1"}).get_json()
        it = self.db.get_item("radarr-1")
        self.assertEqual((r["done"], it["status"], it["fail_count"]), (1, "up_to_date", 0))
        self.assertEqual(self.db.get_item("radarr-2")["status"], "no_source")

    def test_retry_keeps_failures_but_fresh_forgets_them(self):
        self.c.post("/api/fix", json={"action": "retry", "key": "radarr-1"})
        self.assertEqual(self.db.tried_guids("radarr-1"), {"g1"})
        self.assertEqual(self.db.get_item("radarr-1")["fail_count"], 0)
        self.W.submit.assert_called_with("process", "radarr-1")
        self.c.post("/api/fix", json={"action": "fresh", "key": "radarr-1"})
        self.assertEqual(self.db.tried_guids("radarr-1"), set())
        self.assertEqual([r["status"] for r in self.db.list_releases("radarr-1")], ["seen"])

    def test_a_whole_kind_at_once_and_only_that_kind(self):
        r = self.c.post("/api/fix", json={"action": "retry", "kind": "nothing"}).get_json()
        self.assertEqual(r["done"], 2)
        asked = {c.args[1] for c in self.W.submit.call_args_list}
        self.assertEqual(asked, {"radarr-1", "radarr-2"})                   # radarr-3 is another kind

    def test_remove_only_forgets_the_entry(self):
        self.c.post("/api/fix", json={"action": "remove", "key": "radarr-3"})
        self.assertIsNone(self.db.get_item("radarr-3"))

    def test_test_action_runs_the_checks_and_allows_automatic_tries_again(self):
        self.db.upsert_item("radarr-4", app="radarr", title="D", status="failed", path="/q", note="connection refused", fail_count=3)
        self.c.post("/api/fix", json={"action": "test", "kind": "network"})
        self.W.submit.assert_called_with("preflight")
        self.assertEqual(self.db.get_item("radarr-4")["fail_count"], 0)

    def test_state_carries_the_fix_info(self):
        st = self.c.get("/api/state").get_json()
        by = {i["key"]: i for i in st["items"]}
        self.assertEqual(by["radarr-1"]["fix"]["kind"], "nothing")
        self.assertIn("retry", by["radarr-1"]["fix"]["actions"])
        self.assertEqual(by["radarr-3"]["fix"]["kind"], "error")

    def test_state_carries_the_download_overview_and_the_resume_summary(self):
        self.db.upsert_item("radarr-5", app="radarr", title="E", status="running", path="/r")
        ctx = self.app.ctx
        ctx.dlplan["radarr-5"] = {"items": [{"guid": "a", "title": "T", "gb": 9.6, "state": "run", "pct": 65, "gives": [], "proto": ""}],
                                  "total": 3, "done": 1, "gb": 58.0}
        ctx.resume = {"t": 1.0, "searches": 2, "replacements": 0, "downloads": 1, "items": []}
        st = self.c.get("/api/state").get_json()
        e = next(i for i in st["items"] if i["key"] == "radarr-5")
        self.assertEqual((e["dl"]["total"], e["dl"]["items"][0]["pct"]), (3, 65))
        self.assertEqual(st["resume"]["searches"], 2)


if __name__ == "__main__":
    unittest.main()


class PaceOfADownload(unittest.TestCase):
    def test_eta_and_speed_follow_the_last_minute(self):
        p = process.Pace()
        self.assertIsNone(p.eta(10))                       # nothing measured yet
        p.add(10, now=1000); self.assertIsNone(p.eta(10))  # one reading is not enough
        p.add(20, now=1020)                                # 10 % in 20 s
        self.assertEqual(p.eta(20), 160)                   # 80 % left at 0.5 %/s
        self.assertEqual(p.speed(10.0), round(10 * 1024 * 0.5 / 100, 1))
        p.add(20, now=1100)                                # stalled: the old readings left the window
        self.assertIsNone(p.eta(20))

    def test_progress_reaches_the_overview_with_step_eta_and_speed(self):
        ctx = mock.Mock(); ctx.dlplan = {"k": {"items": [{"guid": "g", "pct": 0}], "total": 1, "done": 0, "gb": 1}}
        process._dl_pct(ctx, "k", "g", 42.0, "Downloading (torrent)", "download", 120, 18.5)
        it = ctx.dlplan["k"]["items"][0]
        self.assertEqual((it["pct"], it["step"], it["eta"], it["speed"], it["phase"]), (42.0, "Downloading (torrent)", 120, 18.5, "download"))
        process._dl_pct(ctx, "k", "g", 100.0, "Unpacking / repairing", "post", None, None)
        self.assertEqual(ctx.dlplan["k"]["items"][0]["phase"], "post")
        self.assertIn("since", ctx.dlplan["k"]["items"][0])

    def test_step_names_map_to_phases(self):
        self.assertEqual(downloads.phase_of(downloads.STEP_POST), "post")
        self.assertEqual(downloads.phase_of(downloads.STEP_QUEUED), "queued")
        self.assertEqual(downloads.phase_of(downloads.STEP_USENET), "download")
        self.assertEqual(downloads.phase_of(downloads.STEP_TORRENT), "download")


class HistoryPage(unittest.TestCase):
    def setUp(self):
        d = tempfile.mkdtemp()
        st = config.Settings(os.path.join(d, "s.json"))
        self.db = dbmod.DB(os.path.join(d, "t.db"))
        patcher = mock.patch.object(web, "Worker")
        patcher.start().return_value.status.return_value = {}
        self.addCleanup(patcher.stop)
        self.app = web.create_app(st, self.db, start_worker=True)
        self.c = self.app.test_client()
        self.db.upsert_item("radarr-1", app="radarr", title="Dune", status="done", path="/x")
        self.db.upsert_item("radarr-2", app="radarr", title="Alien", status="no_source", path="/y")

    def test_improved_file_shows_before_after_size_score_and_sources(self):
        self.db.add_change("radarr-1", "applied", size_before=10 * 2**30, size_after=12 * 2**30, score_before=100, score_after=400,
                           video_before="hevc 2160p dv", video_after="hevc 2160p dv",
                           audio_before=["eng ddp 5.1"], audio_after=["eng ddp 5.1", "eng truehd_atmos 7.1"],
                           added=["English TrueHD Atmos 7.1"], removed=[], note="Audio added",
                           sources=[{"release": "Dune.Remux", "indexer": "NZBgeek", "protocol": "usenet", "size_gb": 38.0,
                                     "gives": ["audio eng truehd_atmos"]}])
        r = self.c.get("/api/changes?cat=applied").get_json()
        row = r["rows"][0]
        self.assertEqual((row["title"], row["score_after"], row["added"]), ("Dune", 400, ["English TrueHD Atmos 7.1"]))
        self.assertEqual(row["sources"][0]["indexer"], "NZBgeek")
        self.assertEqual((r["stats"]["files"], r["stats"]["score_gain"], r["stats"]["bytes_delta"], r["stats"]["sources"]),
                         (1, 300, 2 * 2**30, 1))
        self.assertEqual(r["counts"], {"applied": 1})

    def test_nothing_keeps_only_the_latest_check_of_a_file(self):
        for n in ("first", "second"):
            self.db.add_change("radarr-1", "nothing", note=n)
        self.db.add_change("radarr-2", "nothing", note="other")
        r = self.c.get("/api/changes?cat=nothing").get_json()
        self.assertEqual((r["total"], sorted(x["note"] for x in r["rows"])), (2, ["other", "second"]))
        self.assertEqual(self.c.get("/api/changes?cat=nothing&q=ali").get_json()["total"], 1)

    def test_unknown_category_is_refused(self):
        self.assertEqual(self.c.get("/api/changes?cat=x").status_code, 400)

    def test_the_three_outcomes_are_recorded_by_the_work(self):
        from audiograft import finalize
        ctx = self.app.ctx
        with mock.patch.object(finalize.search, "purge_cache"), mock.patch.object(finalize, "_discard_plan"):
            finalize.run_guarded(ctx, "radarr-1", lambda c, k: (_ for _ in ()).throw(process.UpToDate("nothing better by names")))
            finalize.run_guarded(ctx, "radarr-1", lambda c, k: (_ for _ in ()).throw(process.Skip("no suitable version found after several attempts")))
            finalize.run_guarded(ctx, "radarr-2", lambda c, k: (_ for _ in ()).throw(process.Skip("could not start the download: connection refused")))
            finalize.run_guarded(ctx, "radarr-2", lambda c, k: (_ for _ in ()).throw(RuntimeError("boom")))
        c = self.db.change_counts()
        self.assertEqual((c.get("nothing"), c.get("failed")), (1, 2))

    def test_refusing_a_proposal_is_a_failed_line_with_its_sources(self):
        from audiograft import finalize
        plan = {"downloads": [], "sources": [{"release": "R", "indexer": "I", "protocol": "usenet", "size_gb": 1, "gives": ["audio eng dts"]}]}
        self.db.update_item("radarr-1", status="awaiting_approval", plan=json.dumps(plan))
        with mock.patch.object(finalize.search, "purge_cache"):
            finalize.reject(self.app.ctx, "radarr-1")
        row = self.c.get("/api/changes?cat=failed").get_json()["rows"][0]
        self.assertEqual((row["note"], row["sources"][0]["release"]), ("You refused this proposal", "R"))

    def test_older_journal_fills_the_page_once(self):
        self.db.add_history("radarr-1", "modified", "Video: hevc | score 10 -> 30")
        self.db.kv_set("changes_backfilled", False)
        self.db.backfill_changes(); self.db.backfill_changes()
        r = self.c.get("/api/changes?cat=applied").get_json()
        self.assertEqual((r["total"], r["rows"][0]["score_before"], r["rows"][0]["score_after"]), (1, 10, 30))


class SlowTorrentGuard(unittest.TestCase):
    """A torrent that cannot finish soon is dropped instead of freezing the work for days."""

    def _run(self, progress_per_poll, **dl):
        cfg = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cfg["download"].update(dl)
        clock = {"t": 1000.0, "p": 0.0}

        def one(_id):
            return {"state": "downloading", "content_path": ""}

        def files(_id):
            clock["p"] = min(1.0, clock["p"] + progress_per_poll)
            return [{"index": 0, "name": "m.mkv", "size": 1, "progress": clock["p"]}]
        q = mock.Mock(); q.one.side_effect = one; q.files.side_effect = files
        def sleep(s):
            clock["t"] += s
        with mock.patch.object(downloads, "qbit_client", return_value=q), mock.patch.object(downloads.time, "time", lambda: clock["t"]), \
                mock.patch.object(downloads.time, "sleep", sleep), mock.patch.object(downloads, "_qbit_path", return_value="/x.mkv"):
            return downloads.wait_done(cfg, {"client": "qbit", "id": "h", "file": {"index": 0, "name": "m.mkv"}}, {}, lambda *a: None,
                                       45 * 60, 12 * 3600)

    def test_a_slow_torrent_is_dropped_after_measuring(self):
        with self.assertRaises(downloads.TooSlow) as c:
            self._run(0.0005)                       # 0.05 % every 10 s: about 5.5 h for the whole file
        self.assertIn("too slow", str(c.exception))

    def test_a_dead_torrent_is_dropped_after_the_start_delay(self):
        with self.assertRaises(downloads.TooSlow) as c:
            self._run(0.0)
        self.assertIn("dead", str(c.exception))

    def test_a_fast_enough_torrent_is_waited_for(self):
        self.assertEqual(self._run(0.02), "/x.mkv")  # 2 % every 10 s: finishes in about 8 min

    def test_the_guard_can_be_turned_off(self):
        self.assertEqual(self._run(0.002, torrent_max_minutes=0), "/x.mkv")

    def test_a_too_slow_download_picked_up_again_is_not_started_again(self):
        ctx = mock.Mock(); ctx.cfg.return_value = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cand = {"id": "g", "title": "Rel", "size_gb": 9.0, "raw": {"protocol": "torrent"}}
        with mock.patch.object(downloads, "reattach", return_value={"client": "qbit", "id": "H"}), \
                mock.patch.object(downloads, "wait_done", side_effect=downloads.TooSlow("torrent too slow")), \
                mock.patch.object(downloads, "delete") as de, mock.patch.object(downloads, "start") as st:
            with self.assertRaises(process.Skip):
                process.download_source(ctx, "radarr-1", {"key": "radarr-1"}, cand, None)
        de.assert_called_once()
        st.assert_not_called()


class ProtocolSwitch(unittest.TestCase):
    """'Usenet only' really means no torrent, even for a version chosen before the setting was changed."""

    def _cfg(self, mode):
        cfg = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cfg["search"]["protocol_priority"] = mode
        return cfg

    def test_blocked(self):
        self.assertTrue(downloads.blocked(self._cfg("usenet_only"), "torrent"))
        self.assertFalse(downloads.blocked(self._cfg("usenet_only"), "usenet"))
        self.assertTrue(downloads.blocked(self._cfg("torrent_only"), "usenet"))
        self.assertFalse(downloads.blocked(self._cfg("arr"), "torrent"))

    def test_a_torrent_is_never_started_in_usenet_only(self):
        with mock.patch.object(downloads, "qbit_client") as q:
            with self.assertRaises(downloads.DownloadError):
                downloads.start(self._cfg("usenet_only"), {"protocol": "torrent", "magnetUrl": "magnet:?x"}, {}, "T", "tag")
        q.assert_not_called()

    def test_an_old_torrent_is_dropped_not_picked_up(self):
        db = mock.Mock(); db.dl_find.return_value = {"client": "qbit", "dl_id": "H"}
        with mock.patch.dict(downloads.REG, {"db": db}), mock.patch.object(downloads, "delete") as de:
            self.assertIsNone(downloads.reattach(self._cfg("usenet_only"), {"key": "k"}, "g"))
        de.assert_called_once()


class CancelRunning(unittest.TestCase):
    """The Cancel / Start over buttons on a file being worked on."""

    def test_step_stops_a_cancelled_file(self):
        from audiograft.context import Cancelled, Ctx
        ctx = Ctx.__new__(Ctx); ctx.cancelled = {"k"}; ctx.db = mock.Mock()
        with self.assertRaises(Cancelled):
            ctx.step("k", "x")
        ctx.step("other", "x")                       # others are not touched

    def test_run_guarded_cleans_and_restarts(self):
        from audiograft import finalize
        from audiograft.context import Cancelled
        ctx = mock.Mock(); ctx.cancelled = {"k"}; ctx.restart = {"k"}
        def boom(c, k):
            raise Cancelled()
        with mock.patch.object(finalize, "_discard_plan") as dp, mock.patch.object(finalize.search, "purge_cache"):
            finalize.run_guarded(ctx, "k", boom)
        self.assertNotIn("k", ctx.cancelled); self.assertNotIn("k", ctx.restart)
        dp.assert_called_once()
        ctx.worker.submit.assert_called_once_with("process", "k")
        self.assertEqual(ctx.db.update_item.call_args.kwargs["status"], "wanted")

    def test_a_cancelled_download_is_deleted_and_not_turned_into_a_skip(self):
        from audiograft.context import Cancelled
        ctx = mock.Mock(); ctx.cfg.return_value = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        cand = {"id": "g", "title": "Rel", "size_gb": 9.0, "raw": {"protocol": "usenet"}}
        with mock.patch.object(downloads, "reattach", return_value={"client": "sab", "id": "N"}), \
                mock.patch.object(downloads, "wait_done", side_effect=Cancelled()), mock.patch.object(downloads, "delete") as de:
            with self.assertRaises(Cancelled):
                process.download_source(ctx, "k", {"key": "k"}, cand, None)
        de.assert_called_once()


class StoryAndMemory(unittest.TestCase):
    def test_tell_keeps_a_short_story(self):
        from audiograft.context import Ctx
        ctx = Ctx.__new__(Ctx); ctx.story = {}
        import time as _t
        for i in range(60):
            ctx.tell("k", "try", i, "T" * 300, 1.5, "the video")
        self.assertEqual(len(ctx.story["k"]), 40)
        self.assertLessEqual(len(ctx.story["k"][-1]["a"][1]), 140)

    def test_what_a_download_contains_is_written_down(self):
        db = mock.Mock(); db.list_releases.return_value = [{"guid": "g", "info": json.dumps({"video": {"codec": "hevc", "res": "2160p", "hdr": ""}, "audio": []})}]
        ctx = mock.Mock(); ctx.db = db
        mi = mock.Mock(); mi.video = {"codec": "hevc", "res": "2160p", "hdr": "dv", "kbps": 20000}; mi.audio = []
        process.remember(ctx, "k", {"id": "g", "title": "T"}, mi)
        args = db.set_release_info.call_args
        self.assertEqual(args.args[1], "g")
        self.assertEqual(args.kwargs["probed"], 2)
        self.assertEqual(json.loads(json.dumps(args.args[2]))["video"]["hdr"], "dv")


class ScoreIgnoredByDefault(unittest.TestCase):
    def test_new_install_ignores_the_score_and_keeps_the_file_monitored(self):
        cfg = config.Settings(os.path.join(tempfile.mkdtemp(), "s.json")).get()
        self.assertFalse(cfg["preferences"]["optimize_arr_score"])
        self.assertEqual(cfg["preferences"]["arr_score_weight"], 0)
        self.assertFalse(cfg["after"]["require_score_not_lower"])
        self.assertEqual(cfg["after"]["protect"], "never")

    def test_an_older_settings_file_is_upgraded(self):
        d = tempfile.mkdtemp(); p = os.path.join(d, "s.json")
        json.dump({"search": {"_defaults_v": 5}, "preferences": {"optimize_arr_score": True, "arr_score_weight": 1.0},
                   "after": {"require_score_not_lower": True, "protect": "auto"}}, open(p, "w"))
        cfg = config.Settings(p).get()
        self.assertEqual(cfg["preferences"]["arr_score_weight"], 0)
        self.assertFalse(cfg["after"]["require_score_not_lower"])
        self.assertEqual(cfg["after"]["protect"], "never")
        self.assertEqual(cfg["search"]["_defaults_v"], 7)


class AudioKinds(unittest.TestCase):
    """The four tick boxes per language: lossless spatial, lossless, lossy spatial, lossy."""
    def _p(self, kinds, langs=("eng",)):
        p = copy.deepcopy(config.DEFAULTS["preferences"])
        p["audio"].update(languages=list(langs), kinds=kinds, requirements=[])
        return p

    def test_features_of_the_classes(self):
        f = media.features_of
        self.assertIn("lossless_spatial", f("truehd_atmos")); self.assertIn("lossless_spatial", f("dts_x"))
        self.assertIn("lossless", f("dts_x")); self.assertNotIn("lossless_spatial", f("truehd"))
        self.assertIn("lossy_spatial", f("ddp_atmos")); self.assertIn("lossy", f("ddp_atmos"))
        self.assertIn("lossy", f("ac3")); self.assertNotIn("lossy", f("truehd"))
        self.assertIn("lossy", f("dtshd_ma")); self.assertIn("lossy", f("dts_x"))     # their DTS core is inside
        self.assertIn("lossy_spatial", f("dtshd_ma"))                                 # ...so no fallback is wanted for them
        self.assertNotIn("lossy", f("truehd")); self.assertNotIn("lossy_spatial", f("truehd_atmos"))

    def test_wishes_follow_the_ticks(self):
        feats = {r["feature"] for r in prefs.wishes(self._p({"eng": ["lossy_spatial"]}))}
        self.assertEqual(feats, {"lossy_spatial"})
        feats = {r["feature"] for r in prefs.wishes(self._p({"eng": ["lossless_spatial", "lossless"]}))}
        self.assertEqual(feats, {"truehd_atmos", "dts_x", "lossless", "dolby_lossless", "dts_lossless"})

    def test_a_language_without_ticks_gets_the_default(self):
        feats = {r["feature"] for r in prefs.wishes(self._p({"fra": ["lossy"]}, ("eng", "fra")))}
        self.assertIn("truehd_atmos", feats)            # eng: default kinds
        self.assertIn("lossy", feats)                   # fra: its own tick

    def test_migration_gives_the_three_boxes_and_clears_old_wishes(self):
        d = tempfile.mkdtemp(); p = os.path.join(d, "s.json")
        json.dump({"search": {"_defaults_v": 6}, "preferences": {"audio": {"languages": ["eng", "original"],
                   "requirements": [{"language": "eng", "feature": "atmos", "level": "important"}], "pair_lossless": True}}}, open(p, "w"))
        a = config.Settings(p).get()["preferences"]["audio"]
        self.assertEqual(a["kinds"]["eng"], ["lossless_spatial", "lossless", "lossy_spatial"])
        self.assertEqual(a["requirements"], [])


class SyncDensity(unittest.TestCase):
    def test_default_is_eight_spots(self):
        from audiograft import sync
        self.assertEqual(len(sync.check_times(7200, 40, 0)), 8)

    def test_one_window_every_ten_minutes(self):
        from audiograft import sync
        t = sync.check_times(7200, 40, 600)                       # a 2 h film
        self.assertEqual(len(t), 13)                              # start, 10, 20 ... 110 min, end
        self.assertLess(t[0], 400); self.assertGreater(t[-1], 6800)
        self.assertEqual(t, sorted(t))

    def test_a_short_film_keeps_the_eight_spots(self):
        from audiograft import sync
        self.assertEqual(len(sync.check_times(300, 40, 600)), 8)

    def test_a_very_long_film_is_capped(self):
        from audiograft import sync
        self.assertLessEqual(len(sync.check_times(36000, 40, 60)), sync.MAX_POINTS)


class LossyFallback(unittest.TestCase):
    """A Dolby lossless track gets a lossy fallback; a DTS-HD MA one does not need any."""
    cur = None

    def _plan(self, base_cls, lossy_cls=None):
        from helpers_fb import src
        cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", base_cls, 8)])
        cands = []
        if lossy_cls:
            cands.append(src("B", "release", {"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [("eng", lossy_cls, 6)]))
        K = ["lossless_spatial", "lossless", "lossy_spatial", "lossy"]
        p = copy.deepcopy(config.DEFAULTS["preferences"]); p["audio"].update(languages=["eng"], kinds={"eng": K}, requirements=[])
        plan, _ = prefs.plan(p, "eng", cur, cands)
        return plan

    def test_truehd_gets_a_fallback(self):
        plan = self._plan("truehd_atmos", "ddp_atmos")
        self.assertIsNotNone(plan)
        self.assertIn("ddp_atmos", [t["cls"] for t in plan["final_audio"]])

    def test_dts_hd_ma_needs_none(self):
        self.assertIsNone(self._plan("dtshd_ma", "ddp_atmos"))


class BulkRecheck(FixRoute):
    def test_check_all_again_puts_the_up_to_date_files_back_in_line(self):
        self.db.upsert_item("radarr-9", app="radarr", title="Z", status="up_to_date", path="/q")
        self.db.upsert_item("radarr-8", app="radarr", title="Y", status="satisfied", path="/w")
        self.db.add_attempt("radarr-9", "g9", "t", "failed", "x")
        self.W.submit.return_value = True
        r = self.c.post("/api/bulk", json={"action": "recheck"}).get_json()
        self.assertEqual(r["queued"], 2)
        self.assertEqual(self.db.tried_guids("radarr-9"), set())          # what was tried before is forgotten


class PlannerSpeed(unittest.TestCase):
    """200 versions must not mean hours of calculation: only the most useful donors are tried."""
    def test_many_versions_are_planned_fast_and_the_same(self):
        import random
        from helpers_fb import src
        random.seed(3)
        classes = ["truehd_atmos", "truehd", "dtshd_ma", "dts_x", "ddp_atmos", "ddp", "ac3", "dts"]
        cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "ac3", 6)])
        cands = [src(f"c{i}", "release", {"codec": random.choice(["hevc", "av1"]), "res": "2160p", "hdr": random.choice(["dv", "hdr10", ""])},
                     [("eng", random.choice(classes), 6) for _ in range(3)]) for i in range(250)]
        p = copy.deepcopy(config.DEFAULTS["preferences"])
        p["audio"].update(languages=["eng"], kinds={"eng": ["lossless_spatial", "lossless", "lossy_spatial", "lossy"]}, requirements=[])
        t = time.time()
        plan, _ = prefs.plan(p, "eng", cur, cands)
        self.assertLess(time.time() - t, 20)
        self.assertIsNotNone(plan)

    def test_the_pool_keeps_the_best_track_of_each_kind(self):
        from helpers_fb import src
        cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "ac3", 6)])
        best = src("best", "release", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "truehd_atmos", 8)])
        weak = [src(f"w{i}", "release", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "aac", 2)]) for i in range(30)]
        pool = prefs.donor_pool([cur, best] + weak, cur, [{"language": "eng", "feature": "truehd_atmos", "level": "important"}], "eng")
        self.assertIn("best", pool); self.assertIn("existing", pool); self.assertLess(len(pool), 6)


class FinishedFolderMessage(unittest.TestCase):
    def test_error_says_what_was_seen(self):
        from audiograft import downloads
        with self.assertRaises(downloads.DownloadError) as c:
            downloads.pick_file([{"name": "a/movie.iso", "size": 5}, {"name": "a/x.nfo", "size": 1}], {"app": "radarr"})
        self.assertIn(".iso", str(c.exception)); self.assertIn("files seen: 2", str(c.exception))


class OneTrackPerCodecMostChannels(unittest.TestCase):
    def _t(self, cls, ch, lang="eng", title=""):
        return media.AudioTrack(cls=cls, channels=ch, lang=lang, title=title, codec=cls)

    def test_no_stereo_next_to_5_1_of_the_same_codec(self):
        v = {"id": "V", "tracks": [self._t("dtshd_ma", 6), self._t("ac3", 2)]}
        cur = {"id": "C", "tracks": [self._t("ddp", 6)]}
        final = [(v, t) for t in v["tracks"]]
        out, used, gone = prefs.widest_per_language(final, [cur])
        got = sorted((t.cls, t.channels) for _, t in out)
        self.assertEqual(got, [("ddp", 6), ("dtshd_ma", 6)])       # DD+ 5.1 + DTS-HD MA 5.1, no DD 2.0
        self.assertEqual(used, {"C"})

    def test_two_sizes_of_the_same_lossless_codec_keep_the_widest(self):
        v = {"id": "V", "tracks": [self._t("truehd", 2), self._t("truehd", 8), self._t("truehd", 6)]}
        out, _, _ = prefs.widest_per_language([(v, t) for t in v["tracks"]], [])
        self.assertEqual([(t.cls, t.channels) for _, t in out], [("truehd", 8)])

    def test_each_language_and_commentary_are_left_alone(self):
        v = {"id": "V", "tracks": [self._t("ddp", 6), self._t("ddp", 6, "fra"), self._t("ac3", 2, title="Director's Commentary")]}
        out, _, _ = prefs.widest_per_language([(v, t) for t in v["tracks"]], [])
        self.assertEqual(len(out), 3)

    def test_planner_end_to_end_ten_things(self):
        from helpers_fb import src
        cur = src("existing", "existing", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "ddp", 6)])
        flux = src("flux", "release", {"codec": "hevc", "res": "2160p", "hdr": "dv"}, [("eng", "dtshd_ma", 6), ("eng", "ac3", 2)])
        p = copy.deepcopy(config.DEFAULTS["preferences"])
        p["audio"].update(languages=["eng"], kinds={"eng": ["lossless_spatial", "lossless", "lossy_spatial", "lossy"]}, requirements=[])
        plan, why = prefs.plan(p, "eng", cur, [flux])
        self.assertIsNotNone(plan, why)
        got = sorted((a["cls"], a["channels"]) for a in plan["final_audio"])
        self.assertNotIn(("ac3", 2), got)
        self.assertEqual(got, [("ddp", 6), ("dtshd_ma", 6)])


class NameTheUnnamedTracks(unittest.TestCase):
    def test_unnamed_base_tracks_get_a_readable_name(self):
        from audiograft import mux
        with mock.patch.object(mux, "audio_ids", return_value=[1, 2, 3]), mock.patch.object(mux.tools, "exe", return_value="mkvmerge"):
            cmd = mux.build_command("out.mkv", "in.mkv", None, [], None, base_names={0: "English TrueHD Atmos 7.1", 2: "French DD 5.1"})
        self.assertIn("1:English TrueHD Atmos 7.1", cmd)
        self.assertIn("3:French DD 5.1", cmd)
        self.assertLess(cmd.index("1:English TrueHD Atmos 7.1"), cmd.index("in.mkv"))   # an option for the base file comes before it

    def test_label_has_language_codec_and_channels(self):
        t = media.AudioTrack(cls="truehd_atmos", channels=8, lang="eng")
        self.assertEqual(t.label(), "English TrueHD Atmos 7.1")
