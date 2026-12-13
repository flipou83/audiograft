"""Name-level check first, check dates, ignoring failed downloads, one full round before the next scan."""
import json
import os
import tempfile
import time
import unittest

from helpers import ff  # noqa: F401  (puts the project on sys.path)

from audiograft import context, process, search, config, db as dbmod, media, pipeline, worker  # noqa: E402

TMP = tempfile.mkdtemp()


class FakeMI:
    def __init__(self, video, tracks):
        self.video, self.audio, self.size, self.duration = video, tracks, 5 << 30, 7200.0

    def summary(self):
        return {"video": self.video, "audio": []}


def trk(cls, lang="eng", n=0):
    t = media.AudioTrack(ordinal=n, codec=cls, cls=cls, channels=6, lang=lang, bitrate=1_000_000)
    t.features = sorted(media.features_of(cls))
    return t


def cand(cid, codec, cls):
    return {"id": cid, "kind": "release", "title": f"Movie.2020.2160p.{codec}.{cls}-X", "size_gb": 20, "tracks": [trk(cls)],
            "video": {"codec": codec, "res": "2160p", "hdr": "hdr10"}, "raw": {"protocol": "usenet"},
            "penalty": 0.0, "cache": None, "cached": False}


class Base(unittest.TestCase):
    def setUp(self):
        d = tempfile.mkdtemp(dir=TMP)
        self.file = os.path.join(d, "Movie.mkv")
        with open(self.file, "wb") as f:
            f.write(b"x")
        st = config.Settings(os.path.join(d, "s.json"))
        st.update({"preferences": {"arr_score_weight": 0, "video": {"codec_order": ["av1", "hevc"]},
                                   "audio": {"requirements": [{"language": "original", "feature": "lossless", "level": "important"}]}}})
        self.ctx = pipeline.Ctx(st, dbmod.DB(os.path.join(d, "t.db")))
        self.ctx.db.upsert_item("radarr-1", app="radarr", arr_id=1, title="Movie (2020)", path=self.file, orig_lang="eng",
                                status="wanted")
        self.calls, self.dl = [], []
        self._old = (media.probe, search.candidates_for, process.download_source, context.local_path)
        media.probe = lambda p, **k: FakeMI({"codec": "hevc", "res": "2160p", "hdr": "hdr10"}, [trk("ac3")])
        context.local_path = lambda cfg, p, kind="arr": p

    def tearDown(self):
        media.probe, search.candidates_for, process.download_source, context.local_path = self._old

    def run_item(self, cands):
        def fake(ctx, key, item, cur, orig, failed, real, names_only=False):
            self.calls.append(names_only)
            return [c for c in cands if c["id"] not in failed]

        def dl(ctx, key, item, c, cur, on_pct=None):
            self.dl.append(c["id"])
            raise pipeline.Skip("connection refused")
        search.candidates_for, process.download_source = fake, dl
        pipeline.run_guarded(self.ctx, "radarr-1", pipeline.process_item)
        return self.ctx.db.get_item("radarr-1")


class NameCheck(Base):
    def test_nothing_better_by_names_downloads_nothing(self):
        it = self.run_item([cand("a", "hevc", "ac3")])
        self.assertEqual(it["status"], "up_to_date")
        self.assertEqual(self.calls, [True])          # only the name check ran
        self.assertEqual(self.dl, [])
        self.assertGreater(it["checked"], 0)
        self.assertGreater(it["last_names"], 0)
        self.assertIn("checked_names", [h["event"] for h in self.ctx.db.history("radarr-1")])

    def test_upgrade_by_names_goes_to_detail_and_is_recorded(self):
        self.ctx.settings.update({"search": {"probe_mode": "header"}})   # the detailed look is an opt-in
        it = self.run_item([cand("a", "av1", "truehd_atmos")])
        self.assertEqual(self.calls[:2], [True, False])   # names first, then the detailed look
        ev = [h["event"] for h in self.ctx.db.history("radarr-1")]
        self.assertIn("upgrade_possible", ev)
        self.assertIn("download_failed", ev)

    def test_failed_download_ignores_only_that_version(self):
        it = self.run_item([cand("a", "av1", "truehd_atmos")])
        self.assertNotEqual(it["status"], "ignored")           # the file itself is not ignored
        self.assertEqual(self.dl, ["a"])
        self.assertEqual(it["note"].startswith("no improvement"), True)

    def test_failed_release_is_remembered_between_rounds(self):
        self.run_item([cand("a", "av1", "truehd_atmos")])
        self.assertIn("a", self.ctx.db.tried_guids("radarr-1"))


class Rounds(unittest.TestCase):
    def make(self, **search):
        d = tempfile.mkdtemp(dir=TMP)
        st = config.Settings(os.path.join(d, "s.json"))
        st.update({"recheck_days": 30, "search": search})
        ctx = pipeline.Ctx(st, dbmod.DB(os.path.join(d, "t.db")))
        w = worker.Worker.__new__(worker.Worker)
        w.ctx = ctx
        import threading
        w.lock, w.queued, w.current, w.cycle_total = threading.Lock(), set(), None, 0
        return ctx, w

    def test_recently_checked_files_are_left_alone(self):
        ctx, w = self.make()
        now = time.time()
        ctx.db.upsert_item("a", title="a", status="up_to_date", checked=now - 2 * 86400)
        ctx.db.upsert_item("b", title="b", status="up_to_date", checked=now - 40 * 86400)
        ctx.db.upsert_item("c", title="c", status="wanted", checked=0)
        self.assertEqual([i["key"] for i in w.due_items()], ["c", "b"])    # never checked first, then the oldest

    def test_no_new_scan_while_a_round_is_running(self):
        ctx, w = self.make()
        self.assertFalse(w.busy_with_round())
        w.queued.add(("process", "a"))
        self.assertTrue(w.busy_with_round())
        w.queued.clear()
        w.current = ("process", "a")
        self.assertTrue(w.busy_with_round())

    def test_old_database_gets_the_new_columns(self):
        import sqlite3
        d = tempfile.mkdtemp(dir=TMP)
        c = sqlite3.connect(os.path.join(d, "old.db"))
        c.execute("CREATE TABLE items(key TEXT PRIMARY KEY, app TEXT, title TEXT, status TEXT, checked REAL DEFAULT 0, updated REAL DEFAULT 0)")
        c.commit(); c.close()
        db = dbmod.DB(os.path.join(d, "old.db"))
        db.upsert_item("x", title="t", available="{}", last_modified=5)
        self.assertEqual(db.get_item("x")["last_modified"], 5)


if __name__ == "__main__":
    unittest.main()


class Folders(unittest.TestCase):
    def ctx(self, **after):
        d = tempfile.mkdtemp(dir=TMP)
        st = config.Settings(os.path.join(d, "s.json"))
        st.update({"after": after})
        return pipeline.Ctx(st, dbmod.DB(os.path.join(d, "t.db"))), d

    def test_original_not_kept_by_default_and_no_folders(self):
        ctx, _ = self.ctx()
        a = ctx.cfg()["after"]
        self.assertEqual((a["keep_backup"], a["work_dir"], a["archive_dir"]), (False, "", ""))

    def test_archive_copy(self):
        arc = tempfile.mkdtemp(dir=TMP)
        ctx, d = self.ctx(archive_dir=arc)
        f = os.path.join(d, "Movie.mkv")
        with open(f, "wb") as fh:
            fh.write(b"x" * 1000)
        orig = pipeline.shutil.disk_usage
        pipeline.shutil.disk_usage = lambda p: type("U", (), {"free": 1 << 40})()
        try:
            pipeline.archive_copy(ctx, "radarr-1", f)
        finally:
            pipeline.shutil.disk_usage = orig
        self.assertEqual(os.path.getsize(os.path.join(arc, "Movie.mkv")), 1000)
        self.assertIn("archived", [h["event"] for h in ctx.db.history("radarr-1")])

    def test_no_archive_when_folder_empty(self):
        ctx, d = self.ctx()
        f = os.path.join(d, "Movie.mkv")
        with open(f, "wb") as fh:
            fh.write(b"x")
        pipeline.archive_copy(ctx, "k", f)
        self.assertEqual(ctx.db.history("k"), [])

    def test_replace_from_a_work_folder_on_another_disk_and_safety_copy_stays_next_to_file(self):
        bk = tempfile.mkdtemp(dir=TMP)
        ctx, d = self.ctx(backup_dir=bk)            # keep_backup is off: the temporary safety copy stays local
        work = tempfile.mkdtemp(dir=TMP)
        target = os.path.join(d, "Movie.mkv")
        tmp = os.path.join(work, "x.mkv")
        for p, c in ((target, b"old"), (tmp, b"new")):
            with open(p, "wb") as fh:
                fh.write(c)
        real = os.stat
        calls = {"n": 0}

        class S:                                    # pretend the work folder is on a different device
            def __init__(self, st, dev):
                self.st, self.st_dev = st, dev

            def __getattr__(self, k):
                return getattr(self.st, k)

        def fake_stat(p, *a, **k):
            st = real(p, *a, **k)
            return S(st, 99 if str(p).startswith(work) else 1)
        pipeline.os.stat = fake_stat
        try:
            final = pipeline.replace(ctx, "k", target, tmp, ctx.cfg(), force_backup=True)
        finally:
            pipeline.os.stat = real
        self.assertEqual(open(final, "rb").read(), b"new")
        self.assertTrue(os.path.exists(target + ".audiograft-bak"))      # next to the file, not in backup_dir
        self.assertEqual(os.listdir(bk), [])
        self.assertFalse(os.path.exists(tmp))

    def test_browse_endpoint(self):
        from audiograft import web
        d = tempfile.mkdtemp(dir=TMP)
        os.makedirs(os.path.join(d, "movies"))
        st = config.Settings(os.path.join(d, "s.json"))
        app = web.create_app(st, dbmod.DB(os.path.join(d, "t.db")), start_worker=False)
        j = app.test_client().get("/api/browse?path=" + d).get_json()
        self.assertIn("movies", j["dirs"])
