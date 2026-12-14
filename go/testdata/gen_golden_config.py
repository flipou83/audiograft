"""Writes golden_config.json: what the PYTHON Settings does with settings files written by older versions.
Run from the repository root: python3 go/testdata/gen_golden_config.py"""
import json, os, sys, tempfile
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", ".."))
os.environ["AUDIOGRAFT_CONFIG_DIR"] = tempfile.mkdtemp()
from audiograft import config

FILES = [
    {},
    {"mode": "auto", "radarr": {"enabled": True, "url": "http://10.0.0.5:7878", "api_key": "abc"}},
    {"search": {"_defaults_v": 1, "probe_mode": "full", "prowlarr_max_results": 150, "grab_via": "prowlarr"}},
    {"search": {"_defaults_v": 3, "prowlarr_max_results": 150}, "auto_search": False},
    {"search": {"_defaults_v": 5, "respect_profile_min_score": True},
     "preferences": {"optimize_arr_score": True, "arr_score_weight": 2.0, "audio": {"languages": ["eng", "original"]}},
     "after": {"require_score_not_lower": True, "protect": "always"}},
    {"search": {"_defaults_v": 7, "prowlarr_max_results": 150}, "preferences": {"audio": {"languages": ["fra"], "kinds": {"fra": ["lossy"]}}}},
    {"path_maps": {"arr": [{"from": "/data", "to": "/media"}], "download": []}, "ui_language": "fr"},
]
out = []
for f in FILES:
    path = os.path.join(os.environ["AUDIOGRAFT_CONFIG_DIR"], "s.json")
    json.dump(f, open(path, "w"))
    out.append({"file": f, "settings": config.Settings(path).get()})
maps = [{"from": "/a", "to": "/x"}, {"from": "/a/b", "to": "/y/"}, {"from": "C:\\m", "to": "/m"}]
paths = ["/a/file", "/a/b/c", "/a", "/ab/c", "C:\\m\\f\\g.mkv", "", "/zzz"]
out.append({"map_paths": [{"in": p, "out": config.map_path(p, maps)} for p in paths], "maps": maps})
json.dump(out, open(os.path.join(os.path.dirname(__file__), "golden_config.json"), "w"))
print("ok")
