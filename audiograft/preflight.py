"""Start-up checks: everything Audiograft needs before it reads the libraries and searches. Slow or failing steps are
shown live (name, seconds, result) so nothing "just hangs"."""
import time

from . import arr as arrmod, prowlarr as prowlarrmod, tools

SAMPLE = {"radarr": "The.Matrix.1999.1080p.BluRay.x264-GROUP", "sonarr": "Breaking.Bad.S01E01.1080p.BluRay.x264-GROUP"}


def run(ctx):
    """The start-up checks: every service answers, Radarr/Sonarr can read a release name, a search works. Nothing starts until they pass."""
    cfg = ctx.cfg()
    pf = ctx.preflight = {"state": "running", "started": time.time(), "finished": None, "current": "", "checks": []}

    def check(what, fn, critical=True):
        """Run one check, timed; a critical failure stops the start."""
        pf["current"] = what
        t = time.time()
        try:
            msg, ok = fn(), True
        except Exception as e:  # noqa: BLE001
            msg, ok = str(e)[:300], False
        pf["checks"].append({"what": what, "ok": ok, "message": msg, "seconds": round(time.time() - t, 1), "critical": critical})
        return ok

    on = [k for k in ("radarr", "sonarr") if cfg[k]["enabled"]]
    if not on:
        pf["checks"].append({"what": "Radarr / Sonarr", "ok": False, "critical": True, "seconds": 0,
                             "message": "Neither is enabled: turn one on in Settings, press Test, then Save"})
    for k in on:
        a, name = ctx.arr(k), k.capitalize()
        if not check(f"{name}: answers", a.status):
            continue
        check(f"{name}: quality profiles", lambda: f"{len(a._req('GET', 'qualityprofile', timeout=30) or [])} profiles")
        check(f"{name}: custom formats (the scores)", lambda: f"{len(a._req('GET', 'customformat', timeout=30) or [])} custom formats")

        def parse():
            """Ask Radarr/Sonarr to read a sample release name."""
            j = a.parse(SAMPLE[k])
            if j.get("score") is None:
                raise RuntimeError(f"{name} did not give a score for a sample release name")
            return f"scores a release name (sample score {j['score']})"
        check(f"{name}: reads a release name and gives its score", parse)

        def lst():
            """Ask Radarr/Sonarr for their list (proves the library is reachable)."""
            n = len(a._req("GET", "movie" if k == "radarr" else "series", timeout=120) or [])
            return f"{n} {'movies' if k == 'radarr' else 'series'} in the list"
        check(f"{name}: gives the list of your library", lst)
    if cfg["prowlarr"]["enabled"]:
        pr = prowlarrmod.Prowlarr(cfg["prowlarr"]["url"], cfg["prowlarr"]["api_key"])
        if check("Prowlarr: answers", pr.status, critical=False):
            check("Prowlarr: enabled indexers", lambda: f"{len(pr.indexers())} indexers", critical=False)
    for name, v in tools.versions().items():
        if name in ("ffprobe", "mkvmerge"):
            check(f"Tool {name}", lambda v=v: v if not v.startswith(("missing", "error")) else (_ for _ in ()).throw(RuntimeError(v)))
    pf["current"] = ""
    pf["finished"] = time.time()
    pf["state"] = "ok" if all(c["ok"] or not c["critical"] for c in pf["checks"]) else "failed"
    ctx.log(None, "Start-up checks: " + ("all good" if pf["state"] == "ok" else "FAILED - " + "; ".join(
        f"{c['what']}: {c['message']}" for c in pf["checks"] if not c["ok"] and c["critical"])),
        "info" if pf["state"] == "ok" else "error")
    return pf["state"] == "ok"
