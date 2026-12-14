"""Settings storage (JSON file in the config directory) and path helpers."""
import copy
import json
import os
import threading

MASK = "********"
SECRETS = [("prowlarr", "api_key"), ("sabnzbd", "api_key"), ("radarr", "api_key"), ("sonarr", "api_key"), ("qbittorrent", "password"), ("auth", "password")]

DEFAULTS = {
    # "semi": ask for approval in the web page before a file is replaced; "auto": do everything alone
    "mode": "semi",
    # After a library scan, automatically search for items that miss something you asked for
    "auto_search": True,
    "search_order": "worst_video",          # oldest | lowest_score | worst_video | lossy_only | one_language | biggest
    "search_confirmed": False,         # becomes True when you pick the order and press "Start searching"
    "concurrency": 1,                  # how many files are searched/processed at the same time (1 to 8)
    "max_items_per_run": 0,            # 0 = the whole library is processed before the next scan starts
    "scan_interval_minutes": 0,        # 0 = only when you click "Scan"
    "retry_days": 7,                   # (old setting, kept for compatibility)
    "recheck_days": 30,                # a file already checked is not looked at again before N days (new online versions appear over time)
    "radarr": {"enabled": False, "url": "http://radarr:7878", "api_key": ""},
    "sonarr": {"enabled": False, "url": "http://sonarr:8989", "api_key": ""},
    "qbittorrent": {"url": "http://qbittorrent:8080", "username": "", "password": "",
                    "category": "audiograft", "save_path": ""},
    "sabnzbd": {"enabled": False, "url": "http://sabnzbd:8080", "api_key": "", "category": "audiograft"},
    "tdarr": {"enabled": False, "url": "http://tdarr:8265", "library_id": "", "library_movies": "", "library_tv": ""},
    # Path translation. "from" = path as seen by the other program, "to" = path as seen by Audiograft.
    "path_maps": {"arr": [], "download": []},
    "preferences": {
        # Nothing is imposed: every list starts empty = "no preference". You build your own menu in the web page
        # (or let it be filled from Radarr/Sonarr). Order lists are best-first; "ban" lists are never accepted.
        "video": {
            "codec_order": [], "codec_ban": [], "codec_level": "important",             # e.g. av1, hevc, h264
            "resolution_order": [], "resolution_ban": [], "resolution_level": "important",
            "hdr_order": [], "hdr_ban": [], "hdr_level": "nice",                        # dv, hdr10plus, hdr10, hlg, sdr
            # wanted video bitrate window in Mb/s. 0 = automatic (taken from the item's Radarr/Sonarr profile, else none)
            # which cut of the film: theatrical, extended, directors_cut, final_cut, special_edition, ultimate, uncut, unrated
            # resolution + HDR together: 2160p-hdr, 2160p-sdr, 1080p-hdr, 1080p-sdr, 720p, sd  (e.g. ["2160p-hdr", "1080p-sdr"])
            "format_order": [], "format_ban": [], "format_level": "important",
            "edition_order": [], "edition_ban": [], "edition_level": "important",
            "min_mbps": 0, "max_mbps": 0, "kbps_level": "nice",
            "max_gb": 0,                                # optional cap on the size of a downloaded version; 0 = none
            # optional: the final file must stay under a share of the Remux versions found (same resolution)
            "remux_cap": {"enabled": True, "percent": 50, "reference": "largest",   # largest | median | average
                          "rules": []},   # [{codec: av1|hevc|h264|any, hdr: hdr|sdr|any, percent}] first match wins, else "percent"
            "never_downgrade": True,
        },
        "audio": {
            "languages": [],                            # up to 4, in priority order: ISO codes or "original"
            "kinds": {},                                # language -> kinds of sound ticked: lossless_spatial, lossless, lossy_spatial, lossy
            "pair_lossless": False,                     # (old setting, replaced by "kinds")
            "requirements": [],                         # [{language, feature, level}] - the tracks you want
            "remove_codecs": [],                        # dropped when a better track of the same language exists
            "remove_languages": [],                     # ISO codes, e.g. ["rus"]; the original language is never removed...
            "keep_original_language": True,             # ...unless you untick this
        },
        "fallback": "keep_current",                     # keep_current | best_available
        # How much the Radarr/Sonarr custom-format score of the FINAL combined file counts (points per 100 score).
        # 0 = ignore those scores. Needs the file to be renamed to describe its content (after.rename_to_match).
        "optimize_arr_score": False,                     # build files so that Radarr/Sonarr rate them as high as possible
        "arr_score_weight": 0.0,
        "follow_arr_profile": True,                     # use each movie's/series' own Radarr/Sonarr quality profile (resolutions, size limits)
    },
    # Prowlarr: searches all your indexers and hands downloads to the download clients configured IN PROWLARR
    "prowlarr": {"enabled": False, "url": "", "api_key": ""},
    "search": {"source": "auto",                          # auto (Prowlarr if enabled, else Radarr/Sonarr) | prowlarr | arr
               "grab_via": "direct",                      # direct (Audiograft sends it to the client, own category) | auto | prowlarr
               "prowlarr_max_results": 1000,            # results read per search (0 = all)
               "indexer_timeout": 40,                   # seconds an indexer may take before it is skipped
               "max_candidates": 5, "min_seeders": 1, "respect_profile_min_score": False,
               # probe_mode: "none" = trust release names, exactly like Radarr/Sonarr (default, fast) |
               #             "header" = read the first MB of torrents |
               #             "full" = download each version completely and check that it matches its name (thorough, slow)
               # verify_protocol: which versions "full" downloads to check: "usenet" (fast; falls back to any when
               #             SABnzbd is not set up) | "any"
               "precheck_names": True,            # first look at release NAMES only; download/read versions only if a gain looks possible
               "probe_mode": "none", "verify_protocol": "usenet", "probe_top_n": 6, "probe_mb": 12, "full_scan_max": 8,
               # arr = follow the Radarr/Sonarr delay profile; or usenet_first | torrent_first | usenet_only | torrent_only
               "protocol_priority": "arr"},
    "checks": {"duration_tolerance_s": 15, "sync_tolerance_ms": 60, "max_shift_s": 60,
               "sync_every_min": 10,            # compare the sound every N minutes of the film (0 = the 8 fixed spots)
               "verify_video_hash": True},
    "after": {"require_score_not_lower": False,           # never swap in a file rated lower than the one it replaces
              "rename_to_match": True,                    # name the new file after what it really contains (see README)
              "protect": "never",                         # auto | always | never (see README: keeping Radarr/Sonarr from replacing the new file)
              "keep_unused_versions": False, "delete_donor": True,
              # The original file is only needed during the swap (it is put back if anything goes wrong) and is
              # deleted once the new file is verified. Turn keep_backup on to keep it for backup_days.
              "keep_backup": False, "backup_dir": "", "backup_days": 7,
              "work_dir": "",       # where the new file is assembled before it replaces the old one (empty = next to the old file)
              "archive_dir": ""},   # optional: a copy of every file Audiograft assembled is kept here (empty = no copy)
    # keep_versions: keep every fully downloaded version on disk while the item is being worked on (needed to assemble)
    "download": {"stall_minutes": 45, "max_hours": 12, "keep_versions": True, "cache_max_gb": 0,
                 "torrent_max_minutes": 30, "torrent_start_minutes": 5},
    "tools": {"auto_update": True},
    "auth": {"username": "", "password": ""},
    "ui_language": "en",
    "prefs_imported_from": "",                          # which app the preferences were auto-filled from
    "import_notes": [],
}


def config_dir():
    """Folder holding settings, database and tools (/config in Docker)."""
    d = os.environ.get("AUDIOGRAFT_CONFIG_DIR", "/config")
    try:
        os.makedirs(d, exist_ok=True)
        if not os.access(d, os.W_OK):
            raise OSError
    except OSError:
        d = os.path.abspath("./config")
        os.makedirs(d, exist_ok=True)
    return d


def _merge(base, over):
    """Settings overlay: values you saved replace the defaults; anything you never set keeps its default."""
    out = copy.deepcopy(base)
    for k, v in (over or {}).items():
        if isinstance(v, dict) and isinstance(out.get(k), dict):
            out[k] = _merge(out[k], v)
        else:
            out[k] = v
    return out


class Settings:
    """The settings file: loaded once, saved atomically, upgraded when a new version changes defaults."""
    def __init__(self, path=None):
        self.path = path or os.path.join(config_dir(), "settings.json")
        self.lock = threading.RLock()
        self.data = copy.deepcopy(DEFAULTS)
        if os.path.exists(self.path):
            try:
                with open(self.path, encoding="utf-8") as f:
                    self.data = _merge(DEFAULTS, json.load(f))
                if (self.data["search"].get("_defaults_v") or 0) < 2:      # v2: release names are the default way to judge versions
                    self.data["search"]["probe_mode"] = "none"
                    self.data["search"]["_defaults_v"] = 2
                if (self.data["search"].get("_defaults_v") or 0) < 3:       # v3: searching one file after the other is on by default
                    self.data["auto_search"] = True
                    self.data["search"]["_defaults_v"] = 3
                if self.data["search"]["_defaults_v"] < 4:            # v4: results read per search 150 -> 1000
                    if self.data["search"].get("prowlarr_max_results") == 150:
                        self.data["search"]["prowlarr_max_results"] = 1000
                    self.data["search"]["_defaults_v"] = 4
                if self.data["search"]["_defaults_v"] < 5:            # v5: downloads go straight to the client, own category:
                    self.data["search"]["grab_via"] = "direct"        # Radarr/Sonarr never see them in their queue
                    self.data["search"]["_defaults_v"] = 5
                if self.data["search"]["_defaults_v"] < 6:            # v6: the Radarr/Sonarr score is no longer Audiograft's business:
                    self.data["preferences"]["optimize_arr_score"] = False     # the current file is taken as the best one by their
                    self.data["preferences"]["arr_score_weight"] = 0.0         # score; Audiograft only completes it (audio, better
                    self.data["after"]["require_score_not_lower"] = False      # video by YOUR menu) and never un-monitors it
                    self.data["after"]["protect"] = "never"
                    self.data["search"]["respect_profile_min_score"] = False
                    self.data["search"]["_defaults_v"] = 6
                if self.data["search"]["_defaults_v"] < 7:            # v7: audio = tick boxes per language (lossless/lossy, spatial or not)
                    a = self.data["preferences"]["audio"]
                    a["kinds"] = {lg: ["lossless_spatial", "lossless", "lossy_spatial"] for lg in (a.get("languages") or [])}
                    a["requirements"], a["pair_lossless"] = [], False
                    self.data["search"]["_defaults_v"] = 7
            except (OSError, ValueError):
                pass

    def get(self):
        """A private copy of the settings (changing it does not change the real ones)."""
        with self.lock:
            return copy.deepcopy(self.data)

    def masked(self):
        """A copy with passwords and API keys replaced by a placeholder (what the browser receives)."""
        d = self.get()
        for a, b in SECRETS:
            if d.get(a, {}).get(b):
                d[a][b] = MASK
        return d

    def update(self, new):
        """Merge new values into the settings and save the file."""
        with self.lock:
            merged = _merge(self.data, new)
            for a, b in SECRETS:  # a masked value coming back from the UI means "unchanged"
                if merged.get(a, {}).get(b) == MASK:
                    merged[a][b] = self.data.get(a, {}).get(b, "")
            self.data = merged
            tmp = self.path + ".tmp"
            with open(tmp, "w", encoding="utf-8") as f:
                json.dump(self.data, f, indent=2)
            os.chmod(tmp, 0o600)
            os.replace(tmp, self.path)


def map_path(path, maps):
    """Translate a path using [{'from':..,'to':..}] rules (longest prefix wins)."""
    if not path:
        return path
    for m in sorted(maps or [], key=lambda m: -len(m.get("from", ""))):
        src = (m.get("from") or "").rstrip("/\\")
        if src and (path == src or path.startswith(src + "/") or path.startswith(src + "\\")):
            return (m.get("to") or "").rstrip("/") + path[len(src):].replace("\\", "/")
    return path
