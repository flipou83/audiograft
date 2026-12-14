"""The 'restaurant menu': scores every possible combination (video from one version + audio from others)
against the user's priorities, and refuses anything that would be a downgrade."""
import itertools
import re

from . import media

# how good a kind of audio is, for choosing between tracks that all satisfy a wish (then: higher bitrate wins)
CLASS_RANK = {"truehd_atmos": 9, "dts_x": 8, "truehd": 7, "dtshd_ma": 7, "flac": 6, "pcm": 6, "ddp_atmos": 5,
              "dtshd_hra": 4, "ddp": 3, "dts": 2, "ac3": 2, "aac": 1, "opus": 1, "mp3": 0}
AUDIO_BITRATE_BONUS = 3.0      # points for a track at ~6 Mb/s; scales down linearly (more bitrate = better)
VIDEO_BITRATE_BONUS = 2.0
WEIGHT = {"required": 30, "important": 20, "nice": 5}
DOWNLOAD_PENALTY = 0.5     # prefer solutions that need fewer downloads
MIN_GAIN = 1.0             # a change must improve the score by at least this much


MAX_LANGUAGES = 6

# The four kinds of sound you tick for each language (spatial = Dolby Atmos or DTS:X, the sound with 3D position data).
# Each kind turns into wishes; when Dolby AND DTS versions both exist, both are kept (a track that satisfies several
# wishes is of course kept only once). "lossless" is also satisfied by a lossless spatial track (it is a superset).
# The two lossy kinds are the FALLBACK for players that cannot read lossless: a DTS-HD MA / DTS:X track carries its DTS
# core inside and counts as its own fallback; a Dolby lossless track (TrueHD / Atmos) does not, so a lossy track is
# added for it (the best lossy one wins, so DD+ Atmos is preferred over plain DD+ / DD).
KINDS = ("lossless_spatial", "lossless", "lossy_spatial", "lossy")
DEFAULT_KINDS = ["lossless_spatial", "lossless", "lossy_spatial"]
KIND_WISHES = {"lossless_spatial": ["truehd_atmos", "dts_x"],
               "lossless": ["lossless", "dolby_lossless", "dts_lossless"],
               "lossy_spatial": ["lossy_spatial"],
               "lossy": ["lossy"]}


def wishes(prefs):
    """The audio wishes: the ones implied by your language list (each language with the kinds of sound ticked for it:
    lossless spatial, lossless, lossy spatial, lossy) plus your own extra requirements (old settings).
    Without the 'kinds' setting the old behaviour applies (best lossless; 'pair_lossless' = Dolby AND DTS)."""
    a = prefs["audio"]
    out = []
    kinds = a.get("kinds")
    for lg in (a.get("languages") or [])[:MAX_LANGUAGES]:
        if not kinds:                                               # settings from before the tick boxes
            out.append({"language": lg, "feature": "lossless", "level": "important"})
            if a.get("pair_lossless"):
                out.append({"language": lg, "feature": "dolby_lossless", "level": "important"})
                out.append({"language": lg, "feature": "dts_lossless", "level": "important"})
            continue
        for k in (kinds.get(lg) if lg in kinds else DEFAULT_KINDS) or []:
            for f in KIND_WISHES.get(k, []):
                out.append({"language": lg, "feature": f, "level": "important"})
    seen = {(r["language"], r["feature"]) for r in out}
    return out + [r for r in a["requirements"] if (r["language"], r["feature"]) not in seen]


def order_tracks(prefs, orig, final):
    """Final order of the audio tracks [(source, track)]: by language priority, then best quality first
    (lossless before lossy, Atmos/DTS:X first, then bitrate). Without a language list the order is unchanged."""
    langs_ = [orig if lg == "original" else lg for lg in (prefs["audio"].get("languages") or [])[:MAX_LANGUAGES]]
    if not langs_:
        return list(final)

    def key(pair):
        """Sort key of a track: language order, then best codec class, then highest bitrate."""
        t = pair[1]
        lg = orig if t.lang == "und" else t.lang
        return (langs_.index(lg) if lg in langs_ else len(langs_), -CLASS_RANK.get(t.cls, 0), -t.bitrate)
    return sorted(final, key=key)


def tier_of(video):
    """Resolution and HDR in one word: 2160p-hdr, 2160p-sdr, 1080p-hdr, 1080p-sdr, 720p, sd.
    'hdr' covers HDR10, HDR10+, HLG and Dolby Vision."""
    res = video.get("res")
    if res in ("2160p", "1080p"):
        return f"{res}-{'hdr' if hdr_tags(video) - {'sdr'} else 'sdr'}"
    return res


def vfield(video, field_):
    """One field of a video description ('tier' = resolution + HDR together, e.g. 2160p-hdr)."""
    return tier_of(video) if field_ == "tier" else video.get(field_)


def _hdr_for(order, value):
    """'Dolby Vision + HDR10+' is the best of both. A menu written before this class existed does not list it: such a
    file then counts as what it contains (Dolby Vision first, else HDR10+) instead of being ignored."""
    if value == "dv_hdr10plus" and value not in order:
        return "dv" if "dv" in order else "hdr10plus"
    return value


def cap_percent(rc, video):
    """Share of the Remux size allowed for this video: the first matching rule (codec and/or HDR) wins,
    otherwise the default percentage."""
    hdr_class = "sdr" if (video.get("hdr") or "sdr") == "sdr" and not hdr_tags(video) - {"sdr"} else "hdr"
    for r in rc.get("rules") or []:
        if r.get("codec", "any") in ("any", video.get("codec")) and r.get("hdr", "any") in ("any", hdr_class):
            return float(r.get("percent", rc.get("percent", 50)))
    return float(rc.get("percent", 50))


def hdr_tags(video):
    """Every HDR flavour a video carries (a Dolby Vision file may also carry HDR10+ metadata)."""
    tags = {video.get("hdr")}
    if video.get("hdr") == "dv_hdr10plus":
        tags |= {"dv", "hdr10plus"}
    if video.get("dv"):
        tags.add("dv")
    if video.get("hdr10plus"):
        tags.add("hdr10plus")
    return {t for t in tags if t}


def banned_reasons(cfg, video):
    """Why a video is refused by your 'never' lists (codec, resolution, HDR, edition, quality tier). Empty = allowed."""
    out = []
    for field_, ban in (("codec", "codec_ban"), ("res", "resolution_ban"), ("hdr", "hdr_ban"), ("edition", "edition_ban"),
                        ("tier", "format_ban")):
        vals = hdr_tags(video) if field_ == "hdr" else {vfield(video, field_)}
        hit = sorted(v for v in vals & set(cfg.get(ban, [])) if v)
        if hit:
            out.append(f"{field_} {', '.join(hit)} is on your banned list")
    return out


def window(cfg):
    """Wanted video bitrate window in kb/s: your Mb/s values win, else values filled in from Radarr/Sonarr."""
    mn = int((cfg.get("min_mbps") or 0) * 1000) or cfg.get("min_kbps") or 0
    mx = int((cfg.get("max_mbps") or 0) * 1000) or cfg.get("max_kbps") or 0
    return mn, mx


def rank(order, value):
    """Position of a value in your preference order (0 = first choice; len(order) when not listed)."""
    value = _hdr_for(order, value)
    return order.index(value) if value in order else len(order)


def rank_points(order, value, level, strict):
    """Points for a value according to your order and how much that criterion matters; 'strict' makes unlisted values count as worst."""
    value = _hdr_for(order, value)
    w = WEIGHT.get(level, 5)
    if value in order:
        return True, w * (len(order) - order.index(value)) / len(order)
    return (not (level == "required" and strict)), 0.0


def video_ok_for_release(prefs, view, size_gb):
    """Hard filters applied to online versions before they can even be candidates."""
    v, cfg = view["video"], prefs["video"]
    if cfg.get("max_gb") and size_gb and size_gb > cfg["max_gb"]:
        return False, f"{size_gb:.1f} GB > limit"
    return True, ""


def score(prefs, orig, video, tracks, strict=True):
    """-> (valid, score, explanation list)."""
    cfg, ok_all, total, why = prefs["video"], True, 0.0, []
    for key, field_, lvl in (("codec_order", "codec", "codec_level"), ("resolution_order", "res", "resolution_level"),
                             ("hdr_order", "hdr", "hdr_level"), ("edition_order", "edition", "edition_level"),
                             ("format_order", "tier", "format_level")):
        if cfg.get(key):
            ok, pts = rank_points(cfg[key], vfield(video, field_), cfg.get(lvl, "important"), strict)
        else:
            ok, pts = True, 0.0                  # empty list = no preference
        total += pts
        if not ok:
            ok_all = False
            why.append(f"{field_} '{vfield(video, field_)}' not accepted")
    bad = banned_reasons(cfg, video)
    if bad:
        ok_all = False
        total -= 100                             # a banned video always loses against anything allowed
        why.extend(bad)
    mn, mx = window(cfg)
    if video.get("kbps"):
        total += VIDEO_BITRATE_BONUS * min(1.0, video["kbps"] / (mx or 40000))
    kb = video.get("kbps")
    if (mn or mx) and kb:
        inside = (not mn or kb >= mn) and (not mx or kb <= mx)
        lvl = cfg.get("kbps_level", "nice")
        if inside:
            total += WEIGHT.get(lvl, 5)
        elif lvl == "required" and strict:
            ok_all = False
            why.append(f"video bitrate {kb} kb/s outside {mn}-{mx or 'any'}")
    reqs = wishes(prefs)
    for n, r in enumerate(reqs):
        match = [t for t in tracks if media.satisfies(t, r, orig)]
        w = WEIGHT.get(r.get("level", "important"), 20) + 0.01 * (len(reqs) - n)   # list order breaks ties
        if match:
            total += w + AUDIO_BITRATE_BONUS * min(1.0, max(t.bitrate for t in match) / 6_000_000)
        elif r.get("level") == "required" and strict:
            ok_all = False
            why.append(f"missing {r['language']} {r['feature']}")
    return ok_all, total, why


def _no_downgrade(prefs, cur, new):
    """True unless the new video is worse than the current one while 'never replace the video by something worse' is on."""
    cfg = prefs["video"]
    if not cfg.get("never_downgrade", True):
        return True
    for key, f in (("codec_order", "codec"), ("resolution_order", "res"), ("hdr_order", "hdr"),
                   ("edition_order", "edition"), ("format_order", "tier")):
        if cfg.get(key) and rank(cfg[key], vfield(new, f)) > rank(cfg[key], vfield(cur, f)):
            return False
    return True


def _pick_for(req, donors, orig):
    """The best audio track among the donors for one requirement (language + feature), by quality then bitrate."""
    best = None
    for d in donors:
        for t in d["tracks"]:
            if media.satisfies(t, req, orig):
                key = (CLASS_RANK.get(t.cls, 0), t.bitrate, t.channels, t.confirmed)
                if best is None or key > best[0]:
                    best = ((key), d, t)
    return best


def implicit_keeps(prefs, orig, current):
    """Languages the current file has and that you did not ask to remove must survive a change of video source.
    The film's original language is kept even if it is on the removal list, unless you untick the protection."""
    a = prefs["audio"]
    rml, keep_orig = set(a.get("remove_languages", [])), a.get("keep_original_language", True)
    langs = []
    for t in current["tracks"]:
        if t.lang in ("und", "") or t.lang in langs:
            continue
        if t.lang in rml and not (keep_orig and t.lang == orig):
            continue
        langs.append(t.lang)
    return [{"language": l, "feature": "any", "level": "required"} for l in langs]


GBYTES = 1 << 30


def est_size_gb(V, final, duration):
    """Estimated size of the combined file: the video source's size, minus its own audio, plus the chosen audio."""
    size = V.get("size_gb") or 0
    if not size:
        return 0.0
    if duration:
        def gb(t):
            """Estimated size (GB) of an audio track over the whole duration."""
            return (t.bitrate or media._guess_bps(t)) * duration / 8 / GBYTES
        size += sum(gb(t) for _, t in final) - sum(gb(t) for t in V["tracks"])
    return max(size, 0.0)




RES_RANK = {"2160p": 4, "1080p": 3, "720p": 2, "576p": 1, "480p": 1, "360p": 1}


def dupe_name(c):
    """Same release name (punctuation ignored) and size: the same files, whichever indexer offers them."""
    return (re.sub(r"[^a-z0-9]", "", (c.get("title") or "").lower()), round(float(c.get("size_gb") or 0), 1))


def dedupe(candidates):
    """One entry per release: same name (punctuation ignored) and the same size give the same files."""
    seen, out = set(), []
    for c in candidates:
        v = c.get("video") or {}
        k = (re.sub(r"[^a-z0-9]", "", (c.get("title") or "").lower()), round(float(c.get("size_gb") or 0), 1),
             v.get("codec"), v.get("res"), v.get("hdr"), tuple((t.cls, t.channels, t.lang) for t in c.get("tracks") or []))
        if k[0] and k in seen:
            continue
        seen.add(k)
        out.append(c)
    return out


def plan(prefs, orig, current, candidates, scorer=None, arr_weight=0.0, min_score=None, no_lower=False, size_caps=None,
         trace=None):
    """scorer(source, tracks) -> (arr_score|None, title): predicted Radarr/Sonarr custom-format score of a combined file.
    trace (a list): receives, in plain words, how the decision was made (shown on the page and in the log)."""
    info = {"vreason": {}, "ok_v": set(), "pool": [], "cur_arr": None, "n_found": 0}
    n_all = len(candidates)
    candidates = dedupe(candidates)             # the same release from 6 indexers is one version, not six
    info["n_dupes"] = n_all - len(candidates)
    # only 2160p and 1080p versions are worth looking at (anything lower, or unknown, ranks below them anyway)
    floor = min(3, RES_RANK.get((current.get("video") or {}).get("res"), 0))
    low = [c for c in candidates if RES_RANK.get((c.get("video") or {}).get("res"), 0) < floor]
    candidates = [c for c in candidates if c not in low]
    info["n_low"] = len(low)
    plan_, why = _plan(prefs, orig, current, candidates, scorer, arr_weight, min_score, no_lower, size_caps, info)
    if trace is not None:
        trace.extend(_explain(current, candidates, info, plan_, why))
    return plan_, why


def _explain(current, candidates, info, plan_, why):
    """The decision trace: why this combination won (or why nothing was better)."""
    cur_arr, out = info.get("cur_arr"), []
    cv = current["video"]
    out.append(f"Your file: {(cv.get('codec') or '?').upper()} {cv.get('res')} {cv.get('hdr')}"
               + (f", Radarr/Sonarr score {cur_arr}" if cur_arr is not None else ""))
    out.append(f"{len(candidates)} online versions considered; {info['n_found']} usable combinations "
               f"(a version alone, or its video with sound borrowed from other versions of the same cut)")
    vr = info["vreason"]
    ok_v = info["ok_v"]
    if cur_arr is not None:
        better = sorted((c for c in candidates if ((c.get("raw") or {}).get("customFormatScore") or 0) > cur_arr),
                        key=lambda c: -((c.get("raw") or {}).get("customFormatScore") or 0))
        seen_titles = set()
        n = 0
        for c in better:
            t = c.get("title", "")
            if t in seen_titles:
                continue
            seen_titles.add(t)
            n += 1
            if n > 6:
                break
            sc = (c.get("raw") or {}).get("customFormatScore") or 0
            if c["id"] in vr and c["id"] not in ok_v:
                r = vr[c["id"]]
            elif c["id"] in ok_v:
                preds = [p_ for p_ in info["pool"] if p_["v"] == c["id"] and p_["arr"] is not None]
                r = ("as the whole file it would be rated " + str(max(x["arr"] for x in preds)) + " once renamed to describe its content"
                     if preds else "usable, but a combination ranked higher by your menu was preferred")
            else:
                r = "not usable"
            out.append(f"Rated {sc} by Radarr/Sonarr (yours: {cur_arr}): {t[:70]} -> {r}")
        if not better:
            out.append(f"No online version is rated higher than yours ({cur_arr}) by Radarr/Sonarr")
    kp = [p_ for p_ in info["pool"] if p_.get("keep") and p_["arr"] is not None]
    if kp:
        b = max(kp, key=lambda p_: p_["menu"])
        out.append(f"Keeping your video and adding the best sound found: rated {b['arr']} by Radarr/Sonarr "
                   f"(your file: {cur_arr}) -> {'not lower' if cur_arr is None or b['arr'] >= cur_arr else 'LOWER, so refused by the rule \"never lower the Radarr/Sonarr score\"'}")
    if info.get("n_low"):
        out.append(f"{info['n_low']} versions below 1080p (or of unknown resolution) were left out: they rank under 2160p/1080p anyway")
    if info.get("n_dupes"):
        out.append(f"{info['n_dupes']} copies of the same release (found through several indexers) counted once")
    top = sorted((p_ for p_ in info["pool"] if p_["arr"] is not None), key=lambda p_: -p_["arr"])[:5]
    if top:
        out.append("Best predicted Radarr/Sonarr scores of the combined files:")
        for p_ in top:
            out.append(f"   {p_['arr']}  (menu score {p_['menu']}): {p_['text']}")
    out.append(("DECISION: " + (f"take the version {plan_['base_title'][:60]}" if plan_ else why)))
    return out


def _extra(t):
    """A commentary / audio-description track is a different thing, never a duplicate."""
    ti = (t.title or "").lower()
    return "comment" in ti or "descript" in ti


def family(t):
    """Tracks of one family are the same sound in a different size: only the best one is kept per language."""
    return "dolby_lossy" if t.cls in ("ac3", "ddp") else t.cls


def _best_key(t):
    return (t.channels or 0, CLASS_RANK.get(t.cls, 0), t.bitrate or 0)


def widest_per_language(final, donors, current_tracks=()):
    """final: [(source, track)]. Two steps, so that each language ends with ONE track per kind, with the most channels:
    (1) when a donor has a lossy (or lossless) track with MORE channels than the file would get, add it;
    (2) of tracks of the same family in the same language (DD 2.0 next to DD+ 5.1), keep only the best.
    Returns (new_final, ids of the donors used, tracks removed)."""
    final, used = list(final), set()
    lossless = lambda t: t.cls in media.LOSSLESS          # noqa: E731
    for lg in sorted({t.lang for _, t in final}):
        for lossy in (True, False):
            have = [t for _, t in final if t.lang == lg and not _extra(t) and lossless(t) != lossy]
            if not have:
                continue
            top = max(t.channels or 0 for t in have)
            best = None
            for d in donors:
                for t in d["tracks"]:
                    if t.lang == lg and not _extra(t) and lossless(t) != lossy and (t.channels or 0) > top:
                        if best is None or _best_key(t) > _best_key(best[1]):
                            best = (d, t)
            if best:
                final.append((best[0], best[1]))
                used.add(best[0]["id"])
    out, removed, seen = [], [], {}
    for src, t in sorted(final, key=lambda x: _best_key(x[1]), reverse=True):
        if _extra(t):
            out.append((src, t))
            continue
        k = (t.lang, family(t))
        if k in seen:
            removed.append(t)
            continue
        seen[k] = t
        out.append((src, t))
    order = {id(t): i for i, (_, t) in enumerate(final)}
    out.sort(key=lambda x: order[id(x[1])])                   # back to the order they were chosen
    still = {src["id"] for src, _ in out}
    return out, {u for u in used if u in still}, removed


POOL_ABOVE = 14          # with more versions than this, only the most useful ones are tried as donors
POOL_PER_WISH = 3        # ...the best few for each wish (the number of combinations grows with the CUBE of the versions)


def donor_pool(sources, current, order, orig, per=POOL_PER_WISH):
    """Ids of the versions worth trying as sound donors: your current file, plus for each wish the few versions that
    offer the best track for it. Without this, 200 versions would mean millions of combinations (hours of waiting)."""
    keep = {current["id"]}
    for r in order:
        scored = []
        for s_ in sources:
            ks = [(CLASS_RANK.get(t.cls, 0), t.bitrate or 0) for t in s_["tracks"] if media.satisfies(t, r, orig)]
            if ks:
                scored.append((max(ks), s_["id"]))
        scored.sort(reverse=True)
        keep.update(i for _, i in scored[:per])
    return keep


def _plan(prefs, orig, current, candidates, scorer, arr_weight, min_score, no_lower=False, size_caps=None, info=None):
    """The planner: among every combination of one video source + audio tracks from any source, return the best one that beats the current file (or None and the reason).

    Every version seen is considered. A combination is rejected if it breaks a 'never' list, goes below the resolution floor, loses something the file already has, would be rated lower by Radarr/Sonarr (when asked), or exceeds the size cap.
    """
    info = info if info is not None else {"vreason": {}, "ok_v": set(), "pool": [], "cur_arr": None, "n_found": 0}
    """current / candidates: {'id','kind','title','video':{...},'tracks':[AudioTrack]}.
    Returns the best improving combination, or None (plus a reason string)."""
    strict = prefs.get("fallback", "keep_current") == "keep_current"
    for s_ in [current] + list(candidates):              # which cut of the film is each version?
        s_["video"] = {**s_["video"], "edition": s_["video"].get("edition") or media.edition_of(s_.get("title"))}
    cur_ed = current["video"]["edition"]
    reqs = wishes(prefs)
    cur_ok, cur_score, _ = score(prefs, orig, current["video"], current["tracks"], strict=False)
    if strict and not score(prefs, orig, current["video"], current["tracks"], strict=True)[0]:
        # The file you have already misses a REQUIRED thing (e.g. no lossless track). Demanding that every new version
        # fixes it would block every other improvement (a better video codec, a better score). So a version only has to
        # keep everything the current file satisfies (checked below) and improve the total; it cannot be worse.
        strict = False
    keeps = implicit_keeps(prefs, orig, current)
    cur_sat = [r for r in reqs + keeps if any(media.satisfies(t, r, orig) for t in current["tracks"])]
    sources = [current] + candidates
    by_id = {s["id"]: s for s in sources}
    found = []
    order = sorted(reqs, key=lambda r: -WEIGHT.get(r.get("level"), 5)) + keeps
    pool = donor_pool(sources, current, order, orig) if len(sources) > POOL_ABOVE else None
    for V in sources:
        if V is not current and not _no_downgrade(prefs, current["video"], V["video"]):
            info["vreason"][V["id"]] = "would downgrade your video (codec, resolution or HDR below what you have)"
            continue
        # only versions of the SAME cut can lend sound to each other (another cut has another running time)
        others = [s for s in sources if s is not V and s["video"]["edition"] == V["video"]["edition"]
                  and (pool is None or s["id"] in pool)]
        donor_sets = [()] + [(a,) for a in others] + list(itertools.combinations(others, 2))
        for donors in donor_sets:
            final = [(V, t) for t in V["tracks"]]
            used = set()
            for r in order:
                if any(media.satisfies(t, r, orig) for _, t in final):
                    continue
                pick = _pick_for(r, donors, orig)
                if pick:
                    _, d, t = pick
                    final.append((d, t))
                    used.add(d["id"])
            if scorer and arr_weight:
                # the Radarr/Sonarr score may reward a better kind of audio even if your menu did not ask for it:
                # also try adding, per language, the best track a donor has when it beats what the file already has
                for lg in sorted({t.lang for _, t in final if t.lang != "und"}):
                    have = max(CLASS_RANK.get(t.cls, 0) for _, t in final if t.lang == lg)
                    pick = None
                    for d in donors:
                        for t in d["tracks"]:
                            k = (CLASS_RANK.get(t.cls, 0), t.bitrate)
                            if t.lang == lg and k[0] > have and (pick is None or k > pick[0]):
                                pick = (k, d, t)
                    if pick:
                        final.append((pick[1], pick[2]))
                        used.add(pick[1]["id"])
            final, more, _gone = widest_per_language(final, donors)
            used |= more
            if donors and not used:
                continue                      # donor brought nothing: same as the no-donor combo
            tracks = [t for _, t in final]
            # drop unwanted codecs (e.g. opus) only if a better track of the same language remains
            rm = set(prefs["audio"].get("remove_codecs", []))
            dropped, dropped_l = [], []
            if rm:
                keep = []
                for src, t in final:
                    others_same = [x for _, x in final if x is not t and x.lang == t.lang and x.cls not in rm and x.codec not in rm]
                    if src is V and (t.cls in rm or t.codec in rm) and others_same:
                        dropped.append(t.ordinal)
                    else:
                        keep.append((src, t))
                final = keep
            rml = set(prefs["audio"].get("remove_languages", []))
            if rml:
                keep_orig = prefs["audio"].get("keep_original_language", True)
                keep = []
                for src, t in final:
                    protected = keep_orig and t.lang == orig
                    if src is V and t.lang in rml and not protected and len(final) - len(dropped_l) > 1:
                        dropped.append(t.ordinal)
                        dropped_l.append(t)
                    else:
                        keep.append((src, t))
                final = keep
            tracks = [t for _, t in final]
            est = est_size_gb(V, final, current.get("duration"))
            capd = (size_caps or {}).get(V["video"].get("res"))
            if capd:                              # the share depends on codec / HDR when you set rules for them
                capd = {**capd, "cap": capd["ref"] * cap_percent(prefs["video"].get("remux_cap") or {}, V["video"]) / 100}
            if capd and est > capd["cap"] and (donors or dropped or V is not current):
                info["vreason"].setdefault(V["id"], f"too big for your size cap ({est:.1f} GB > {capd['cap']:.1f} GB)")
                continue                      # bigger than your cap (a share of the Remux size); the untouched file is exempt
            valid, sc, why = score(prefs, orig, V["video"], tracks, strict=strict)
            if not valid:
                info["vreason"].setdefault(V["id"], "does not meet your required criteria: " + "; ".join(why)[:120])
                continue
            sat_new = [r for r in reqs + keeps if any(media.satisfies(t, r, orig) for t in tracks)]
            if any(r not in sat_new for r in cur_sat):
                info["vreason"].setdefault(V["id"], "would lose something your file already has")
                continue                      # never lose something the file already satisfies
            ids = {V["id"], *used} - {current["id"]}
            downloads = len(ids)
            sc -= sum(DOWNLOAD_PENALTY + by_id[i].get("penalty", 0.0) for i in ids)
            if True:
                info["ok_v"].add(V["id"]); info["n_found"] += 1
                ed_order = prefs["video"].get("edition_order") or []
                found.append({"video_source": V["id"], "score_new": round(sc, 2), "score_cur": round(cur_score, 2),
                        "_V": V, "_tracks": tracks, "edition": V["video"]["edition"],
                        "_switch": V["video"]["edition"] != cur_ed,
                        "_pref": bool(ed_order) and rank(ed_order, V["video"]["edition"]) < rank(ed_order, cur_ed),
                        "base_title": V.get("title", ""), "est_size_gb": round(est, 1),
                        "size_cap_gb": round(capd["cap"], 1) if capd else None,
                        "final_audio": [{"cls": t.cls, "channels": t.channels, "bitrate": t.bitrate, "lang": t.lang} for t in tracks],
                        "donors": [{"source": s["id"], "tracks": [t.ordinal for src, t in final
                                    if src["id"] == s["id"] and src is not V]} for s in sources
                                   if s["id"] in used and s is not V],
                        "order": ([{"src": src["id"], "ordinal": t.ordinal} for src, t in order_tracks(prefs, orig, final)]
                                  if prefs["audio"].get("languages") else None),
                        "drop": dropped, "downloads": downloads,
                        "keep_base_tracks": [t.ordinal for src, t in final if src is V]})
    if not found:
        return None, ("no combination satisfies your required criteria"
                      + (" and stays under your Remux size cap" if size_caps else ""))
    # another cut of the film (e.g. extended instead of theatrical) only if you rank it higher in your list of
    # editions, or if Radarr/Sonarr would rate the resulting file higher (checked below)
    scoring = bool(scorer and arr_weight)
    found = [f for f in found if not f["_switch"] or f["_pref"] or scoring]
    if not found:
        return None, "no combination of the same cut of the film satisfies your criteria"
    cur_total, pool = cur_score, found
    if scorer and arr_weight:
        # predict the Radarr/Sonarr score of the best few combined files and let it count in the ranking
        cur_arr, _ = scorer(current, current["tracks"])
        ranked = sorted(found, key=lambda f: -f["score_new"])
        pool = list(found)                      # EVERY usable combination is rated: no arbitrary limit
        keep = [f for f in ranked if f["_V"] is current]
        info["cur_arr"] = cur_arr
        info["keep_ids"] = [id(f) for f in keep]
        # one Radarr/Sonarr question per distinct file name (many combinations give the same name), asked in parallel
        memo = {}

        def sig(f):
            """Signature of a combination (video source + track types): two combinations with the same signature are the same thing."""
            return (f["_V"]["id"], tuple((t.cls, t.channels, t.bitrate) for t in f["_tracks"]))
        todo = {}
        for f in pool:
            todo.setdefault(sig(f), f)
        if len(todo) > 1:
            from concurrent.futures import ThreadPoolExecutor
            with ThreadPoolExecutor(8) as ex:
                for k_, r_ in zip(todo, ex.map(lambda f: scorer(f["_V"], f["_tracks"]), todo.values())):
                    memo[k_] = r_
        else:
            for k_, f in todo.items():
                memo[k_] = scorer(f["_V"], f["_tracks"])
        for f in pool:
            f["arr_score_cur"] = cur_arr
            f["arr_score"], _ = memo[sig(f)]
            info["pool"].append({"v": f["_V"]["id"], "arr": f["arr_score"], "menu": f["score_new"], "keep": id(f) in info["keep_ids"],
                                 "text": f"{f['base_title'][:60]}" + (f" + sound from {len(f['donors'])} other version(s)" if f["donors"] else "")})
        if cur_arr is not None:
            cur_total += arr_weight * cur_arr / 100
            for f in pool:
                if f["arr_score"] is not None:
                    f["score_new"] = round(f["score_new"] + arr_weight * f["arr_score"] / 100, 2)
        pool = [f for f in pool if not f["_switch"] or f["_pref"]
                or (f["arr_score"] is not None and cur_arr is not None and f["arr_score"] > cur_arr)]
        if not pool:
            return None, "another cut of the film would not be rated higher than your current one"
        if no_lower and cur_arr is not None:
            # adding better sound to YOUR video is the purpose of the program: the Radarr/Sonarr score never vetoes it
            ok = [f for f in pool if f["arr_score"] is None or f["arr_score"] >= cur_arr
                  or (f["_V"] is current and f["donors"])]
            if not ok:
                return None, f"every combination would be rated lower than your current file ({cur_arr}) by Radarr/Sonarr"
            pool = ok
        if min_score is not None:
            ok = [f for f in pool if f["arr_score"] is None or f["arr_score"] >= min_score]
            if not ok:
                return None, f"no combination would reach the minimum score of your Radarr/Sonarr profile ({min_score})"
            pool = ok
    best = max(pool, key=lambda f: f["score_new"])
    best["score_cur"] = round(cur_total, 2)
    for f in found:
        for k_ in ("_V", "_tracks", "_switch", "_pref"):
            f.pop(k_, None)
    if best["score_new"] < cur_total + MIN_GAIN:
        return None, f"no improvement (best possible {best['score_new']} vs current {round(cur_total, 2)})"
    best["donors"] = [d for d in best["donors"] if d["tracks"]]
    return best, "ok"
