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
