"""Web page + JSON API (Flask)."""
import base64
import gzip
import hmac
import threading
import json
import os
import time

import requests
from flask import Flask, Response, jsonify, request, send_from_directory

from . import fixes, janitor, selfupdate, inflight, advisor, arr as arrmod, autoconf, pipeline, prowlarr as prowlarrmod, qbit as qbmod, sab as sabmod, tools
from .config import Settings
from .db import DB
from .worker import Worker

STATIC = os.path.join(os.path.dirname(__file__), "static")


def friendly_error(e, url=None):
    """A short sentence a person can act on, instead of a Python traceback line."""
    where = f" ({url})" if url else ""
    if isinstance(e, requests.exceptions.ConnectionError):
        return f"Cannot reach the service{where}: wrong address or port, or the service is stopped"
    if isinstance(e, requests.exceptions.Timeout):
        return f"No answer from the service{where}: it did not respond in time"
    if isinstance(e, requests.exceptions.MissingSchema):
        return "The address must start with http:// or https://"
    text = str(e)
    if any(x in text for x in ("Max retries exceeded", "NameResolutionError", "Connection refused", "Failed to resolve")):
        return f"Cannot reach the service{where}: wrong address or port, or the service is stopped"
    if "timed out" in text.lower():
        return f"No answer from the service{where}: it did not respond in time"
    code = getattr(getattr(e, "response", None), "status_code", None)
    if code in (401, 403) or "401" in text[:60] or "Unauthorized" in text:
        return f"The service{where} refused the login: check the API key / user name / password"
    if code == 404:
        return f"Address found but nothing answers there{where}: check the address and port"
    return str(e)[:250]


def qbit_used(q):
    """qBittorrent has no on/off switch: it counts as used once its address or login was changed from the default."""
    return bool(q.get("username") or q.get("password") or (q.get("url") and q["url"].rstrip("/") != "http://qbittorrent:8080"))


def _scan_view_of(ctx):
    """The inventory progress, in the shape the web page expects (without the heavy per-file details)."""
    si = dict(ctx.scan_info or {})
    si.pop("meta", None)
    apps = {}
    for k, a in (si.get("apps") or {}).items():
        a = dict(a)
        m = a.pop("meta", None) or {}
        a["note"] = m.get("note", "") or a.get("note", "")
        a["total"] = a.get("total") or m.get("total")
        apps[k] = a
    si["apps"] = apps
    return si


def create_app(settings=None, db=None, start_worker=True):
    """Build the web application: read settings, open the database, start the worker, and declare every route (/api/...).

    Routes only read/write settings and the database, or put jobs in the worker's queue; the real work is never done in a
    request, so the page never freezes.
    """
    from .config import config_dir
    settings = settings or Settings()
    db = db or DB(os.path.join(config_dir(), "audiograft.db"))
    ctx = pipeline.Ctx(settings, db)
    from . import downloads as _dl
    _dl.attach(db)
    try:
        db.backfill_changes()              # once: the History page starts with what the older journal knows
    except Exception:  # noqa: BLE001
        pass
    if start_worker:
        db.reset_stale()
    worker = Worker(ctx) if start_worker else None
    app = Flask(__name__, static_folder=None)
    app.ctx, app.worker = ctx, worker
    ctx.worker = worker
    cache = {"tools": (0, {})}

    @app.before_request
    def auth():
        """Optional HTTP login (settings 'auth'): every request needs it when a user name is set; /api/health is always open."""
        a = settings.get()["auth"]
        if not a["username"]:
            return None
        h = request.headers.get("Authorization", "")
        if h.startswith("Basic "):
            try:
                u, _, p = base64.b64decode(h[6:]).decode().partition(":")
                if hmac.compare_digest(u, a["username"]) and hmac.compare_digest(p, a["password"]):
                    return None
            except Exception:  # noqa: BLE001
                pass
        return Response("Login required", 401, {"WWW-Authenticate": 'Basic realm="Audiograft"'})

    @app.get("/")
    def index():
        """The single-page web interface (static/index.html)."""
        return send_from_directory(STATIC, "index.html")

    state_cache = {"t": 0.0, "body": b"", "gz": b""}
    state_lock = threading.Lock()

    @app.get("/api/state")
    def state():
        """The whole picture, built at most once per 1.5 s (several tabs / a slow phone must not multiply the work),
        and sent compressed: with thousands of files the raw JSON is several MB."""
        with state_lock:
            if time.time() - state_cache["t"] > 1.5:
                body = _build_state().encode()
                state_cache.update(t=time.time(), body=body, gz=gzip.compress(body, 3))
            body, gz = state_cache["body"], state_cache["gz"]
        if "gzip" in request.headers.get("Accept-Encoding", ""):
            return Response(gz, mimetype="application/json", headers={"Content-Encoding": "gzip", "Vary": "Accept-Encoding"})
        return Response(body, mimetype="application/json")

    def _build_state():
        """Everything the page shows, in one JSON: items, queue, journal, scan progress, versions. Cached for a second or two."""
        items = db.list_items()
        for i in items:
            i["current"] = json.loads(i["current"]) if i.get("current") else None
            i["plan"] = json.loads(i["plan"]) if i.get("plan") else None
            i["available"] = json.loads(i["available"]) if i.get("available") else None
            i["decision"] = json.loads(i["decision"]) if i.get("decision") else None
            if i["status"] in ("running", "queued") and ctx.stages.get(i["key"]):
                i["stages"] = ctx.stages[i["key"]]
            fx = fixes.classify(i)
            if fx:                                                    # "To fix": what is wrong and which buttons to offer
                fx["tries"] = i.get("fail_count") or 0
                fx["retry_at"] = fixes.next_try(i, time.time())
                i["fix"] = fx
            if ctx.story.get(i["key"]) and i["status"] not in ("up_to_date", "satisfied", "done"):
                i["story"] = ctx.story[i["key"]][-14:]                 # what the search tried, step by step
            if i["status"] == "running" and ctx.dlplan.get(i["key"]):
                i["dl"] = ctx.dlplan[i["key"]]               # "version 2 of 3": see process.publish_dl
        if time.time() - cache["tools"][0] > 300:
            cache["tools"] = (time.time(), tools.versions())
        return json.dumps({"items": items, "counts": db.counts(), "worker": worker.status() if worker else {},
                        "now": time.time(), "preflight": ctx.preflight, "phase": _phase(), "confirmed": bool(settings.get().get("search_confirmed")), "waiting": inflight.waiting(), "memory": inflight.memory(), "version": __import__("audiograft").VERSION, "tools": cache["tools"][1], "mode": settings.get()["mode"], "scan": _scan_view_of(ctx), "resume": ctx.resume,
                        "journal": [{"t": r["ts"], "event": r["event"], "detail": (r["detail"] or "")[:240], "key": r["item_key"],
                                     "title": r["title"] or r["item_key"], "app": r["app"]} for r in db.recent_history(14)],
                        "stats24": db.history_stats(time.time() - 86400),
                        "recent": [{"t": r["ts"] if "ts" in r else None, "level": r["level"], "msg": r["msg"]}
                                   for r in db.recent_logs(8)],
                        "enabled": {k: bool(settings.get()[k].get("enabled")) for k in ("radarr", "sonarr", "prowlarr")}}, separators=(",", ":"))

    @app.get("/api/settings")
    def get_settings():
        """Settings with passwords and API keys hidden (they are never sent to the browser)."""
        return jsonify(settings.masked())

    def import_from_arr(app_name, apply):
        """Read the quality profile / size limits / custom formats of the most used profile and turn them into
        a suggested preference menu. With apply=True the suggestion is saved (the user can still edit it)."""
        cfg = settings.get()
        c = cfg[app_name]
        a = arrmod.Arr(app_name, c["url"], c["api_key"])
        items = [i for i in db.list_items() if i["app"] == app_name] or list(a.items())
        pid = autoconf.most_used_profile(items)
        if not pid:
            return {"ok": False, "message": f"no {app_name} item with a quality profile found yet"}
        summary = a.profile_summary(pid)
        patch, notes = autoconf.suggest(summary, cfg["preferences"])
        if apply:
            settings.update({"preferences": patch, "prefs_imported_from": app_name,
                             "import_notes": [f"From {app_name.capitalize()}:"] + notes})
        return {"ok": True, "profile": summary["name"], "notes": notes, "patch": patch}

    @app.post("/api/import/<app_name>")
    def import_prefs(app_name):
        """Fill your preferences from the quality profile used by most of your files in Radarr/Sonarr."""
        if app_name not in ("radarr", "sonarr"):
            return jsonify({"ok": False, "message": "unknown app"}), 404
        try:
            return jsonify(import_from_arr(app_name, True))
        except Exception as e:  # noqa: BLE001
            return jsonify({"ok": False, "message": str(e)})

    def import_clients(override=None):
        """Read the download clients configured in Prowlarr and fill in ours (address; keys/passwords only when
        Prowlarr shows them - otherwise you type them once)."""
        cfg = settings.get()
        c = {**cfg["prowlarr"], **{k: v for k, v in (override or {}).items() if v not in (None, "", "********")}}
        if not c.get("url") or not c.get("api_key"):
            return {"ok": False, "message": "Fill in the Prowlarr address and API key first"}
        found = prowlarrmod.Prowlarr(c["url"], c["api_key"]).download_clients()
        patch, notes = {}, []
        q = next((x for x in found if x["kind"] == "qbittorrent" and x["enabled"]), None)
        if q:
            patch["qbittorrent"] = {"url": prowlarrmod.client_url(q)}
            for k in ("username", "password"):
                if q[k]:
                    patch["qbittorrent"][k] = q[k]
            notes.append(f"qBittorrent found in Prowlarr: {patch['qbittorrent']['url']}")
            if not q["password"] and not cfg["qbittorrent"]["password"]:
                notes.append("qBittorrent password is hidden by Prowlarr: type it in Settings")
        s = next((x for x in found if x["kind"] == "sabnzbd" and x["enabled"]), None)
        if s:
            patch["sabnzbd"] = {"url": prowlarrmod.client_url(s), "enabled": True}
            if s["api_key"]:
                patch["sabnzbd"]["api_key"] = s["api_key"]
            notes.append(f"SABnzbd found in Prowlarr: {patch['sabnzbd']['url']}")
            if not s["api_key"] and not cfg["sabnzbd"]["api_key"]:
                notes.append("SABnzbd API key is hidden by Prowlarr: type it in Settings")
        if not patch:
            names = ", ".join(sorted({f"{x['kind']}{'' if x['enabled'] else ' (disabled)'}" for x in found})) or "none"
            return {"ok": False, "message": "No qBittorrent or SABnzbd found in Prowlarr's download clients (Prowlarr has: " + names + ")"}
        notes.append("Addresses are as Prowlarr sees them; if Audiograft reaches them under another name, adjust them.")
        settings.update(patch)
        return {"ok": True, "notes": notes}

    advice_job = {"lock": threading.Lock(), "running": False, "result": None}

    def report_for(app_name, pid, items, refresh=False):
        """Score advice for one quality profile (cached 10 minutes): what each choice is worth, best reachable score, what to change by hand."""
        cfg = settings.get()
        lang = cfg.get("ui_language", "en")
        ck = (app_name, pid, lang, json.dumps(cfg["preferences"], sort_keys=True))
        rep = None if refresh else advisor.cached(ck)
        if rep is None:
            c = cfg[app_name]
            a = arrmod.Arr(app_name, c["url"], c["api_key"])
            summary = a.profile_summary(pid)
            rep = {"error": "no item"}
            for it in items[:5]:                     # the first title that Radarr/Sonarr recognise by name
                rep = advisor.analyse(a, app_name, summary, it, cfg["preferences"], lang)
                if "error" not in rep:
                    break
            advisor.store(ck, rep)
        return rep

    @app.get("/api/advice")
    def advice():
        """For each quality profile in use: what Radarr/Sonarr give to each choice, the best score reachable with
        your menu, and what to change by hand in the profile."""
        refresh = request.args.get("refresh") == "1"
        job = advice_job
        with job["lock"]:
            if refresh and not job["running"]:
                job["result"] = None
            if job["result"] is None and not job["running"]:
                job["running"] = True
                def _work():
                    """Compute the advice in the background (the page polls until it is ready)."""
                    try:
                        job["result"] = _advice_compute(refresh)
                    except Exception as e:  # noqa: BLE001
                        job["result"] = [{"error": str(e)}]
                    finally:
                        job["running"] = False
                threading.Thread(target=_work, daemon=True, name="advice").start()
            if job["result"] is None:
                return jsonify({"pending": True})
            return jsonify(job["result"])

    def _advice_compute(refresh):
        """Compute the advice for the three most used profiles of each application (slow: it asks Radarr/Sonarr many times)."""
        cfg, out = settings.get(), []
        for app_name in ("radarr", "sonarr"):
            if not cfg[app_name]["enabled"]:
                continue
            by = {}
            for i in db.list_items():
                if i["app"] == app_name and i.get("profile_id"):
                    by.setdefault(i["profile_id"], []).append(i)
            for pid, its in sorted(by.items(), key=lambda kv: -len(kv[1]))[:3]:
                try:
                    rep = dict(report_for(app_name, pid, its, refresh))
                except Exception as e:  # noqa: BLE001
                    rep = {"error": str(e)}
                rep.update(app=app_name, items=len(its))
                out.append(rep)
        return jsonify(out)

    @app.get("/api/poster/<key>")
    def poster(key):
        """Poster of a movie or series, taken from Radarr/Sonarr (needs its API key, so the browser asks us)."""
        it = db.get_item(key)
        if not it:
            return Response(status=404)
        d = os.path.join(config_dir(), "posters")
        os.makedirs(d, exist_ok=True)
        fn = os.path.join(d, "".join(ch for ch in key if ch.isalnum() or ch in "-_") + ".jpg")
        if not os.path.exists(fn) or os.path.getsize(fn) < 500:
            try:
                c = settings.get()[it["app"]]
                mid = it["arr_id"] if it["app"] == "radarr" else it.get("series_id")
                got = None
                for suffix in ("poster-250.jpg", "poster-500.jpg", "poster.jpg"):
                    r = requests.get(f"{c['url'].rstrip('/')}/MediaCover/{mid}/{suffix}", headers={"X-Api-Key": c["api_key"]},
                                     params={"apikey": c["api_key"]}, timeout=10)
                    if r.ok and r.content and r.headers.get("content-type", "").startswith("image"):
                        got = r.content
                        break
                if not got:
                    return Response(status=404)
                with open(fn, "wb") as f:
                    f.write(got)
            except Exception:  # noqa: BLE001
                return Response(status=404)
        resp = send_from_directory(d, os.path.basename(fn), mimetype="image/jpeg")
        resp.headers["Cache-Control"] = "max-age=604800"
        return resp

    @app.get("/api/forecast/<key>")
    def forecast(key):
        """Score of this title in Radarr/Sonarr now, and the best a file can reach under your menu."""
        it = db.get_item(key)
        if not it or not it.get("profile_id"):
            return jsonify({"error": "unknown item"})
        try:
            cfg = settings.get()
            c = cfg[it["app"]]
            cur = arrmod.Arr(it["app"], c["url"], c["api_key"]).file_score(it)
            rep = report_for(it["app"], it["profile_id"], [it])
            return jsonify({"current": cur.get("score"), "profile": rep.get("profile"),
                            "best_menu": (rep.get("best_menu") or {}).get("score"),
                            "best_any": (rep.get("best_any") or {}).get("score"), "error": rep.get("error")})
        except Exception as e:  # noqa: BLE001
            return jsonify({"error": str(e)})

    @app.post("/api/import-clients")
    def import_clients_route():
        """Copy the download clients configured in Prowlarr into Audiograft's settings."""
        try:
            return jsonify(import_clients(request.get_json(silent=True) or {}))
        except Exception as e:  # noqa: BLE001
            return jsonify({"ok": False, "message": friendly_error(e, (request.get_json(silent=True) or {}).get("url") or settings.get()["prowlarr"]["url"])})

    @app.post("/api/tdarr/libraries")
    def tdarr_libraries():
        """List the libraries of a Tdarr server, to choose which ones Audiograft asks to rescan."""
        body = request.get_json(silent=True) or {}
        url = (body.get("url") or settings.get()["tdarr"]["url"] or "").rstrip("/")
        if not url:
            return jsonify({"ok": False, "message": "Fill in the Tdarr address first"})
        try:
            r = requests.post(url + "/api/v2/cruddb", timeout=20,
                              json={"data": {"collection": "LibrarySettingsJSONDB", "mode": "getAll", "docID": ""}})
            r.raise_for_status()
            libs = [{"id": x.get("_id"), "name": x.get("name") or x.get("_id")} for x in (r.json() or []) if x.get("_id")]
            return jsonify({"ok": True, "libraries": libs})
        except Exception as e:  # noqa: BLE001
            return jsonify({"ok": False, "message": friendly_error(e, url)})

    @app.post("/api/settings")
    def set_settings():
        """Save settings at once; the slow network imports that may follow run in the background."""
        settings.update(request.get_json(force=True))     # writing the file: instant
        threading.Thread(target=_after_save, daemon=True, name="after-save").start()   # slow network imports: in the background
        return jsonify(settings.masked())

    def _after_save():
        """After saving: if Prowlarr is set up but no download client is, read the clients from Prowlarr."""
        cfg = settings.get()
        if cfg["prowlarr"]["enabled"] and cfg["prowlarr"]["api_key"] and not cfg["qbittorrent"]["url"] \
                and not cfg["sabnzbd"]["url"]:
            try:                                   # first time: take the download clients from Prowlarr
                import_clients()
            except Exception:  # noqa: BLE001
                pass
        if not cfg["prefs_imported_from"]:             # first time Radarr/Sonarr are configured: auto-fill the menu
            for name in ("radarr", "sonarr"):
                if cfg[name]["enabled"] and cfg[name]["api_key"]:
                    try:
                        if import_from_arr(name, True).get("ok"):
                            break
                    except Exception:  # noqa: BLE001
                        continue

    @app.get("/api/logs")
    def logs():
        """Log lines (all, or one file's), newest first."""
        return jsonify(db.logs(request.args.get("item") or None, int(request.args.get("after", 0)),
                               int(request.args.get("limit", 400))))

    @app.get("/api/releases/<key>")
    def rels(key):
        """Versions seen online for one file (versions that failed to download are hidden)."""
        out = [r for r in db.list_releases(key) if r.get("status") != "failed"]     # versions that failed to download do not count
        for r in out:
            r["info"] = json.loads(r["info"]) if r.get("info") else None
            r.pop("raw", None)
        return jsonify(out)

    @app.get("/api/browse")
    def browse():
        """List the sub-folders of a folder inside the container (for the folder picker of the settings page)."""
        path = os.path.normpath(request.args.get("path") or "/") or "/"
        try:
            names = sorted(n for n in os.listdir(path) if os.path.isdir(os.path.join(path, n)) and not n.startswith("."))
        except OSError as e:
            return jsonify({"path": path, "error": str(e), "dirs": [], "parent": os.path.dirname(path)})
        free = None
        try:
            free = round(__import__("shutil").disk_usage(path).free / (1 << 30), 1)
        except OSError:
            pass
        return jsonify({"path": path, "parent": os.path.dirname(path.rstrip("/")) or "/", "dirs": names,
                        "free_gb": free, "writable": os.access(path, os.W_OK)})

    def paths_report(cfg):
        """Check that Audiograft can see the folders of Radarr/Sonarr and of the download clients (folder translation)."""
        out = []
        from .config import map_path

        def seen(kind, label, p):
            """One line of the folder check."""
            q = map_path(p, cfg["path_maps"].get(kind, []))
            out.append({"what": label, "path": p, "seen_as": q, "ok": os.path.isdir(q)})
        for app_name in ("radarr", "sonarr"):
            c = cfg[app_name]
            if c.get("enabled"):
                try:
                    for rf in arrmod.Arr(app_name, c["url"], c["api_key"])._req("GET", "rootfolder"):
                        seen("arr", f"{app_name.capitalize()} root folder", rf["path"])
                except Exception as e:  # noqa: BLE001
                    out.append({"what": app_name.capitalize() + " folders", "path": "", "ok": False, "error": friendly_error(e, c.get("url"))})
        q = cfg["qbittorrent"]
        if qbit_used(q):
            try:
                seen("download", "qBittorrent save folder",
                     qbmod.QBit(q["url"], q["username"], q["password"])._call("GET", "app/defaultSavePath").text.strip())
            except Exception as e:  # noqa: BLE001
                out.append({"what": "qBittorrent folders", "path": "", "ok": False, "error": friendly_error(e, q.get("url"))})
        sb = cfg["sabnzbd"]
        if sb.get("enabled"):
            try:
                cd = sabmod.SAB(sb["url"], sb["api_key"])._get(mode="get_config", section="misc")["config"]["misc"]["complete_dir"]
                seen("download", "SABnzbd completed folder", cd)
            except Exception as e:  # noqa: BLE001
                out.append({"what": "SABnzbd folders", "path": "", "ok": False, "error": friendly_error(e, sb.get("url"))})
        return out

    @app.post("/api/check-paths")
    def check_paths():
        """Can this container see the folders that Radarr/Sonarr and the download clients talk about?"""
        try:
            return jsonify(paths_report(settings.get()))
        except Exception as e:  # noqa: BLE001  never answer with a bare HTTP 500
            return jsonify([{"what": "Check", "path": "", "ok": False, "error": friendly_error(e)}])

    @app.post("/api/scan")
    def scan():
        """Start the inventory of both libraries."""
        return jsonify({"queued": worker.submit("scan")})

    @app.get("/api/history/<key>")
    def history(key):
        """History of one file."""
        return jsonify(db.history(key))

    @app.post("/api/items/<key>/search")
    def search(key):
        if request.args.get("fresh"):
            db.clear_attempts(key)
        db.add_history(key, "manual_search", "started by you")
        return jsonify({"queued": worker.submit("process", key)})

    @app.post("/api/bulk")
    def bulk():
        """One click for many files: search every improvable file, approve every waiting replacement, retry every problem,
        or check everything again (optionally one app only)."""
        b = request.get_json(silent=True) or {}
        action, only = b.get("action"), b.get("app")
        table = {"search": (("wanted",), "process"), "approve": (("awaiting_approval",), "finalize"),
                 "retry": (("no_source", "failed", "skipped"), "process"),
                 "recheck": (("satisfied", "up_to_date", "done"), "process")}
        if action not in table:
            return jsonify({"error": "unknown action"}), 400
        statuses, kind = table[action]
        n = 0
        for it in db.list_items():
            if it["status"] not in statuses or (only and it["app"] != only):
                continue
            if kind == "process":
                db.clear_attempts(it["key"])
                db.add_history(it["key"], "manual_search", "started by you (all)")
            n += bool(worker.submit(kind, it["key"]))
        return jsonify({"queued": n})

    @app.get("/api/changes")
    def changes():
        """The History page. ?cat=applied|failed|nothing, ?q=title part, ?limit, ?offset. Also the totals of the three
        categories and, for the improved ones, a summary (size, score, sources)."""
        cat = request.args.get("cat", "applied")
        if cat not in ("applied", "failed", "nothing"):
            return jsonify({"error": "unknown category"}), 400
        total, rows = db.changes(cat, request.args.get("q", "").strip(), min(200, int(request.args.get("limit", 30))),
                                 int(request.args.get("offset", 0)))
        app_rows = db.q("SELECT size_before, size_after, score_before, score_after, sources FROM changes WHERE outcome='applied'")
        gained = [r["score_after"] - r["score_before"] for r in app_rows if r["score_after"] is not None and r["score_before"] is not None]
        sizes = [r["size_after"] - r["size_before"] for r in app_rows if r["size_after"] is not None and r["size_before"] is not None]
        n_src = 0
        for r in app_rows:
            try:
                n_src += len(json.loads(r["sources"] or "[]"))
            except ValueError:
                pass
        idx = db.q("SELECT indexer, COUNT(*) n FROM sources_used WHERE outcome='applied' AND indexer<>'' GROUP BY indexer ORDER BY n DESC LIMIT 6")
        stats = {"files": len(app_rows), "sources": n_src, "score_gain": sum(gained), "score_avg": round(sum(gained) / len(gained)) if gained else None,
                 "bytes_delta": sum(sizes), "indexers": idx}
        return jsonify({"cat": cat, "total": total, "rows": rows, "counts": db.change_counts(), "stats": stats})

    @app.post("/api/fix")
    def fix():
        """The buttons of the "To fix" group. Body: {action, key} for one file, or {action, kind[, app]} for every file with
        that kind of problem. Actions: retry, fresh, rescan, remove, ignore, free_space, test, scan (see fixes.ACTIONS)."""
        b = request.get_json(silent=True) or {}
        action = b.get("action")
        if action not in ("retry", "fresh", "rescan", "remove", "ignore", "free_space", "test", "scan"):
            return jsonify({"error": "unknown action"}), 400
        if action in ("test", "scan"):
            if worker and action == "test":
                ctx.preflight["state"] = "queued"
                worker.submit("preflight")
            elif worker:
                worker.submit("scan")
            for it in db.list_items():                       # the connections may be the cause: allow the automatic tries again
                if fixes.classify(it) and (not b.get("kind") or fixes.classify(it)["kind"] == b["kind"]):
                    db.update_item(it["key"], fail_count=0)
            state_cache["t"] = 0.0
            return jsonify({"done": 0, "started": True})
        todo = []
        for it in db.list_items():
            fx = fixes.classify(it)
            if not fx or (b.get("key") and it["key"] != b["key"]) or (not b.get("key") and fx["kind"] != b.get("kind")):
                continue
            if b.get("app") and it["app"] != b["app"]:
                continue
            todo.append(it)
        n = 0
        if action == "free_space":                           # clean the download drive first, then try again
            def _free():
                try:
                    janitor.sweep(ctx, aggressive=True)
                finally:
                    for it in todo:
                        db.update_item(it["key"], fail_count=0)
                        worker.submit("process", it["key"])
            threading.Thread(target=_free, daemon=True, name="free-space").start()
            return jsonify({"done": len(todo), "started": True})
        for it in todo:
            k = it["key"]
            if action in ("retry", "fresh"):
                if action == "fresh":
                    db.clear_attempts(k)
                    db.unfail_releases(k)
                db.update_item(k, fail_count=0)
                db.add_history(k, "manual_search", "started by you (" + ("from zero" if action == "fresh" else "another version") + ")")
                n += bool(worker.submit("process", k))
            elif action == "ignore":
                db.update_item(k, status="up_to_date", note="Left as it is, by you", step="", checked=time.time(), fail_count=0)
                db.add_history(k, "ignored", "left as it is, by you")
                n += 1
            elif action == "remove":
                db.delete_item(k)
                n += 1
            elif action == "rescan":
                def _rescan(item=it):
                    from .scan import heal_missing
                    if heal_missing(ctx, item) == "still":
                        return
                    if db.get_item(item["key"]):
                        worker.submit("process", item["key"])
                threading.Thread(target=_rescan, daemon=True, name="rescan-one").start()
                n += 1
        state_cache["t"] = 0.0
        return jsonify({"done": n})

    @app.post("/api/items/<key>/approve")
    def approve(key):
        """Replace the file with the prepared combination (queued in the main lane, never behind searches)."""
        return jsonify({"queued": worker.submit("finalize", key)})

    @app.post("/api/items/<key>/reject")
    def reject(key):
        """Refuse a proposal: its downloads are deleted and those versions are not proposed again."""
        pipeline.reject(ctx, key)
        return jsonify({"ok": True})

    @app.post("/api/pause")
    def pause():
        """Pause or resume: the file in progress finishes, nothing new starts."""
        worker.paused = bool((request.get_json(silent=True) or {}).get("paused"))
        state_cache["t"] = 0.0
        return jsonify(worker.status())

    @app.post("/api/queue/first")
    def queue_first():
        """Search this file before all the others (it keeps the chosen order for the rest)."""
        key = (request.get_json(silent=True) or {}).get("key")
        if worker and key:
            worker.pinned = [key] + [k for k in worker.pinned if k != key]
            worker.next_keys = [key] + [k for k in worker.next_keys if k != key]
            state_cache["t"] = 0.0
        return jsonify({"ok": True})

    @app.post("/api/item/cancel")
    def item_cancel():
        """Stop the work on this file now: its downloads are removed. Body: {key, restart}: with restart=true the file is
        searched again from zero right after (what was tried before is forgotten)."""
        b = request.get_json(silent=True) or {}
        key = b.get("key")
        it = db.get_item(key) if key else None
        if not it:
            return jsonify({"error": "unknown file"}), 404
        if it["status"] in ("running", "queued"):
            ctx.cancelled.add(key)                 # the work stops at its next step (a few seconds)
            if b.get("restart"):
                ctx.restart.add(key)
        else:                                      # nothing is running for it: only the restart part is left
            if b.get("restart") and worker:
                db.clear_attempts(key)
                db.unfail_releases(key)
                db.update_item(key, fail_count=0)
                worker.submit("process", key)
        state_cache["t"] = 0.0
        return jsonify({"ok": True})

    @app.post("/api/queue/skip")
    def queue_skip():
        """Leave this file for later: it counts as checked now and comes back after the re-check delay."""
        key = (request.get_json(silent=True) or {}).get("key")
        if key:
            ctx.db.update_item(key, checked=time.time())
            if worker:
                worker.pinned = [k for k in worker.pinned if k != key]
                worker.next_keys = [k for k in worker.next_keys if k != key]
            state_cache["t"] = 0.0
        return jsonify({"ok": True})

    @app.post("/api/queue/settings")
    def queue_settings():
        """Order of the searches and number of searches at the same time: effective immediately."""
        d = request.get_json(silent=True) or {}
        upd = {}
        if "order" in d:
            if d["order"] not in ("worst_video", "lowest_score", "oldest", "lossy_only", "one_language", "biggest"):
                return jsonify({"error": "unknown order"}), 400
            upd["search_order"] = d["order"]
        if "concurrency" in d:
            upd["concurrency"] = max(1, min(8, int(d["concurrency"])))
        if "auto_search" in d:
            upd["auto_search"] = bool(d["auto_search"])
        if upd:
            settings.update(upd)
            state_cache["t"] = 0.0
        return jsonify({"ok": True, **upd})

    @app.post("/api/tools/update")
    def tools_update():
        """Update ffmpeg/MKVToolNix now."""
        try:
            msgs = tools.update_all()
        except Exception as e:  # noqa: BLE001
            msgs = [f"failed: {e}"]
        cache["tools"] = (time.time(), tools.versions())
        return jsonify({"messages": msgs, "tools": cache["tools"][1]})

    @app.get("/api/tools")
    def tools_now():
        """Versions of the external tools."""
        cache["tools"] = (time.time(), tools.versions())
        return jsonify(cache["tools"][1])

    def run_test(svc, sec):
        """Test one service with the given address/key: a real call, with its answer as the message."""
        if svc in ("radarr", "sonarr"):
            return arrmod.Arr(svc, sec["url"], sec["api_key"]).status()
        if svc == "prowlarr":
            return prowlarrmod.Prowlarr(sec["url"], sec["api_key"]).status()
        if svc == "qbittorrent":
            return "qBittorrent " + qbmod.QBit(sec["url"], sec["username"], sec["password"]).version()
        if svc == "sabnzbd":
            return "SABnzbd " + sabmod.SAB(sec["url"], sec["api_key"]).version()
        if svc == "tdarr":
            r = requests.get(sec["url"].rstrip("/") + "/api/v2/status", timeout=15)
            r.raise_for_status()
            return "Tdarr reachable"
        raise KeyError(svc)

    def _phase():
        """Where the start-up is: checking, choose where to start, or searching."""
        pf = ctx.preflight.get("state")
        if pf in ("pending", "queued", "running", "failed"):
            return "checking"
        if ctx.scan_info.get("running") or (worker and worker._scan_pending()):
            return "scanning"
        if not settings.get().get("search_confirmed"):
            return "choose"
        return "searching"

    @app.post("/api/start-search")
    def start_search():
        """Pick the order and let the automatic search begin."""
        order = (request.get_json(silent=True) or {}).get("order", "worst_video")
        if order not in ("worst_video", "lowest_score", "oldest", "lossy_only", "one_language", "biggest"):
            return jsonify({"error": "unknown order"}), 400
        settings.update({"search_order": order, "search_confirmed": True, "auto_search": True})
        return jsonify({"ok": True})

    @app.post("/api/preflight")
    def rerun_preflight():
        """Run the start-up checks again."""
        if worker:
            ctx.preflight["state"] = "queued"
            worker.submit("preflight")
        return jsonify({"ok": True})

    @app.get("/api/diagnostics")
    def diagnostics():
        """Where each thread is right now and which calls are waiting: open /api/diagnostics when something looks stuck."""
        return jsonify({"waiting": inflight.waiting(0), "threads": inflight.stacks(), "worker": worker.status() if worker else {}})

    @app.get("/api/update-check")
    def update_check():
        """Is a newer version published on GitHub than the one running? (read-only: the install is done by Watchtower)"""
        import re as _re
        mine = __import__("audiograft").VERSION
        try:
            r = requests.get("https://raw.githubusercontent.com/flipou83/audiograft/main/audiograft/__init__.py", timeout=10)
            m = _re.search(r'VERSION\s*=\s*"([^"]+)"', r.text) if r.ok else None
            if not m:
                return jsonify({"running": mine, "error": f"GitHub answered HTTP {r.status_code}, version not found"})
            return jsonify({"running": mine, "published": m.group(1), "newer": m.group(1) != mine,
                            "overlay": selfupdate.has_overlay()})
        except requests.RequestException as e:
            return jsonify({"running": mine, "error": friendly_error(e)})

    @app.post("/api/update/install")
    def update_install():
        """Download the newest code from GitHub, check it, then restart Audiograft by itself."""
        if worker and any(k == "finalize" for k, _ in list(worker.running)):
            return jsonify({"error": "A file is being replaced right now: wait for it to finish, then update."}), 409
        try:
            v = selfupdate.install()
        except selfupdate.NeedsImage as e:
            return jsonify({"error": str(e)}), 409
        except selfupdate.UpdateError as e:
            return jsonify({"error": str(e)}), 500
        selfupdate.restart()
        return jsonify({"ok": True, "version": v})

    @app.post("/api/update/reset")
    def update_reset():
        """Go back to the code built into the image."""
        selfupdate.reset()
        selfupdate.restart()
        return jsonify({"ok": True})

    @app.post("/api/test-search")
    def test_search():
        """A real, timed search through the whole chain: Prowlarr -> indexers -> Radarr/Sonarr reading a result."""
        cfg = settings.get()
        steps = []

        def stage(name, fn):
            """Run one step of the timed test, recording how long it took and whether it worked."""
            t = time.time()
            try:
                out = fn()
                steps.append({"ok": True, "what": name, "seconds": round(time.time() - t, 1), "message": out})
                return True
            except Exception as e:  # noqa: BLE001
                steps.append({"ok": False, "what": name, "seconds": round(time.time() - t, 1), "message": friendly_error(e)})
                return False
        box = {}
        pr = prowlarrmod.Prowlarr(cfg["prowlarr"]["url"], cfg["prowlarr"]["api_key"])

        def search():
            box["r"] = pr._req("GET", "search", params={"query": "The Matrix 1999", "type": "search", "indexerIds": -1,
                                                       "categories": [prowlarrmod.MOVIE_CATS], "limit": 50}, timeout=45) or []
            names = {}
            for x in box["r"]:
                names[x.get("indexer", "?")] = names.get(x.get("indexer", "?"), 0) + 1
            return f"{len(box['r'])} results from " + (", ".join(f"{k} ({v})" for k, v in sorted(names.items())) or "no indexer")
        if stage("Prowlarr searches all indexers (limit 45 s)", search) and box["r"]:
            arr_cfg = cfg["radarr"]
            ar = arrmod.Arr("radarr", arr_cfg["url"], arr_cfg["api_key"])
            stage("Radarr reads one result name", lambda: f"score {ar.parse(box['r'][0].get('title') or '').get('score')}")
        return jsonify({"ok": all(x["ok"] for x in steps), "steps": steps})

    @app.post("/api/test/<svc>")
    def test(svc):
        # test with the values currently typed in the form (merged over the saved ones)
        """Connection test of one service, using the values currently typed in the form (not only the saved ones)."""
        body = request.get_json(silent=True) or {}
        cfg = settings.get()
        sec = {**cfg.get(svc, {}), **{k: v for k, v in (body or {}).items() if v not in (None, "********")}}
        if svc not in ("radarr", "sonarr", "prowlarr", "qbittorrent", "sabnzbd", "tdarr"):
            return jsonify({"ok": False, "message": "unknown service"}), 404
        try:
            return jsonify({"ok": True, "message": run_test(svc, sec)})
        except Exception as e:  # noqa: BLE001
            return jsonify({"ok": False, "message": friendly_error(e, sec.get("url"))})

    @app.post("/api/selfcheck")
    def selfcheck():
        """Everything that must work for Audiograft to do its job, in one go (used by the Library page)."""
        cfg, out = settings.get(), []
        for svc, label in (("radarr", "Radarr"), ("sonarr", "Sonarr"), ("prowlarr", "Prowlarr"), ("qbittorrent", "qBittorrent"),
                           ("sabnzbd", "SABnzbd"), ("tdarr", "Tdarr")):
            sec = cfg[svc]
            on = sec.get("enabled") if "enabled" in sec else qbit_used(sec)
            if not on:
                continue
            try:
                out.append({"what": label, "ok": True, "message": run_test(svc, sec)})
            except Exception as e:  # noqa: BLE001
                out.append({"what": label, "ok": False, "message": friendly_error(e, sec.get("url"))})
        for r in paths_report(cfg):
            parts = [r.get("path") or "", r.get("error") or ""]
            if not r["ok"] and not r.get("error"):
                parts.append("not visible from Audiograft: mount this folder in the container (same path)")
            out.append({"what": r["what"], "ok": r["ok"], "message": " - ".join(x for x in parts if x) or "ok"})
        for name, v in tools.versions().items():
            out.append({"what": name, "ok": not v.startswith(("missing", "error")), "message": v})
        try:
            from . import diagnose
            out.extend(diagnose.audit(ctx))
        except Exception as e:  # noqa: BLE001
            out.append({"what": "Diagnosis", "ok": False, "message": f"could not run: {e}"})
        if not any(o["what"] in ("Radarr", "Sonarr") for o in out):
            out.insert(0, {"what": "Radarr / Sonarr", "ok": False, "message": "Neither is enabled: turn one on in Settings"})
        return jsonify(out)

    @app.get("/api/health")
    def health():
        """Always answers {ok: true}: used while the program restarts after an update."""
        return jsonify({"ok": True})

    return app
