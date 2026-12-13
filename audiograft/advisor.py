"""Audiograft and Radarr/Sonarr working together.

Radarr/Sonarr rate a file with the custom formats of its quality profile, read from the FILE NAME. Audiograft can
therefore ask them, for invented names such as 'Movie.2020.2160p.WEB-DL.DV.AV1.TrueHD.Atmos.7.1-GRP', how they would
rate such a file. From that we learn: what each choice (codec, HDR, resolution, audio) is worth in the profile, the best
score a file can reach under your Audiograft menu, and where the profile and your menu disagree. We never change
your profiles: we tell you what to change by hand."""
import itertools
import time

from . import titles

VCODEC = {"av1": "AV1", "hevc": "x265", "h264": "x264"}
HDRW = {"dv_hdr10plus": ["DV", "HDR10Plus"], "dv": ["DV"], "hdr10plus": ["HDR10Plus"], "hdr10": ["HDR10"], "hlg": ["HLG"], "sdr": []}
RESW = {"2160p": "2160p", "1080p": "1080p", "720p": "720p", "sd": "480p"}
AUDIO = {"truehd_atmos": 8, "dts_x": 8, "ddp_atmos": 6, "truehd": 8, "dtshd_ma": 6, "flac": 2, "ddp": 6, "ac3": 6,
         "aac": 2, "opus": 6}
FEATURE_CLASSES = {"truehd_atmos": ["truehd_atmos"], "ddp_atmos": ["ddp_atmos"], "dts_x": ["dts_x"],
                   "atmos": ["truehd_atmos", "ddp_atmos"], "lossless": ["truehd", "dtshd_ma", "flac"],
                   "dolby_lossless": ["truehd_atmos", "truehd"], "dts_lossless": ["dts_x", "dtshd_ma"],
                   "any": list(AUDIO)}
MAX_GRID = 400
_CACHE = {}


def base_name(item):
    """A made-up file name stem from a title, to ask Radarr/Sonarr what a file like this would score."""
    t = item["title"].replace("(", " ").replace(")", " ")
    return ".".join(t.split())


EDWORDS = {"theatrical": [], "extended": ["Extended"], "directors_cut": ["Directors", "Cut"], "final_cut": ["Final", "Cut"],
           "special_edition": ["Special", "Edition"], "ultimate": ["Ultimate", "Cut"], "uncut": ["UNCUT"],
           "unrated": ["UNRATED"]}


GROUPS = [("codec", list(VCODEC)), ("hdr", list(HDRW)), ("res", list(RESW)), ("audio", list(AUDIO)),
          ("edition", list(EDWORDS))]

def build(base, res, codec, hdr, audio, edition="theatrical"):
    """A full invented release name for given resolution/codec/HDR/audio/edition."""
    w = [base] + EDWORDS.get(edition, []) + [RESW[res], "WEB-DL"] + HDRW[hdr]
    aw = titles.audio_words([{"cls": audio, "channels": AUDIO[audio], "bitrate": 1}]) if audio else []
    return ".".join(w + ([VCODEC[codec]] if codec else []) + aw) + "-GRP"


class Scorer:
    """Asks Radarr/Sonarr to rate invented names (cached)."""
    def __init__(self, arr, item):
        self.arr, self.item, self.cache, self.calls = arr, item, {}, 0

    def __call__(self, title):
        if title not in self.cache:
            self.calls += 1
            info = self.arr.parse(title)
            ok = self.arr.is_same_item(info, self.item) and info.get("score") is not None
            self.cache[title] = (info["score"], set(info["formats"])) if ok else None
        return self.cache[title]


def _accepted(order, ban, universe):
    """The values of a preference list that are allowed (not banned)."""
    return [v for v in (order or universe) if v not in ban and v in universe]


def prefs_wishes(prefs):
    """The audio wishes of your preferences, as the planner reads them."""
    from . import prefs as P
    return P.wishes(prefs)


def _wished_classes(reqs):
    """The audio classes that would satisfy your wishes."""
    out = []
    for r in reqs:
        for c in FEATURE_CLASSES.get(r.get("feature"), []):
            if c not in out:
                out.append(c)
    return out


def analyse(arr, app, summary, item, prefs, lang="en"):
    """-> report dict, or {'error': text}."""
    fr = lang == "fr"

    def say(en, fr_):
        """Pick the French or English text."""
        return fr_ if fr else en
    V, A = prefs["video"], prefs["audio"]
    sc = Scorer(arr, item)
    base = base_name(item)
    codecs = _accepted(V.get("codec_order"), V.get("codec_ban", []), list(VCODEC))
    hdrs = _accepted(V.get("hdr_order"), V.get("hdr_ban", []), list(HDRW))
    ress = _accepted(V.get("resolution_order"), V.get("resolution_ban", []), list(RESW))
    wished = _wished_classes(prefs_wishes(prefs))
    removed = set(A.get("remove_codecs", []))
    audios = [c for c in (wished or list(AUDIO)) if c not in removed] or list(AUDIO)
    fmt_score = dict(summary["formats"])
    b = dict(res=(ress or ["1080p"])[0], codec=None, hdr="sdr", audio=None, edition="theatrical")     # neutral reference name
    base_t = build(base, **b)
    ref = sc(base_t)
    if ref is None:
        return {"error": say("Radarr/Sonarr could not match a test name to this title, so no score can be predicted "
                             "(needs Radarr 5+ / Sonarr 4+).",
                             "Radarr/Sonarr n'a pas reconnu un nom de test pour ce titre : impossible de prédire un "
                             "score (il faut Radarr 5+ / Sonarr 4+).")}
    # 1. what each choice is worth on its own (compared with the reference name)
    rows = {}
    for g, values in GROUPS:
        if g == "edition" and app != "radarr":
            continue                                   # cuts of the film only exist for movies
        rows[g] = []
        for v in values:
            t = build(base, **{**b, g: v})
            r = sc(t)
            if r is None:
                continue
            gained = sorted(r[1] - ref[1])
            lost = sorted(ref[1] - r[1])
            rows[g].append({"value": v, "score": r[0], "delta": r[0] - ref[0], "gained": gained, "lost": lost,
                            "cf_scores": {n: fmt_score.get(n) for n in gained + lost}})
    # 2. best reachable score under your menu, and the best the profile allows at all
    def best(cs, hs, rs, au):
        """Best-scoring combination of codec/HDR/resolution/audio (bounded search)."""
        top = None
        for c, h, a_ in itertools.islice(itertools.product(cs, hs, au), MAX_GRID):
            t = build(base, res=rs[0], codec=c, hdr=h, audio=a_)
            r = sc(t)
            if r and (top is None or r[0] > top["score"]):
                top = {"score": r[0], "title": t, "formats": sorted(r[1])}
        return top
    best_menu = best(codecs, hdrs, ress, audios)
    best_any = best(list(VCODEC), list(HDRW), ress, list(AUDIO))

    # 3. advice
    advice = []

    def add(level, en, fr_):
        """Add one line of advice (level + text)."""
        advice.append({"level": level, "text": say(en, fr_)})
    where = {"radarr": "Radarr", "sonarr": "Sonarr"}[app]
    prof = summary["name"]
    path_en = f"{where} > Settings > Profiles > '{prof}' > Custom Formats"
    path_fr = f"{where} > Paramètres > Profils > « {prof} » > Formats personnalisés"

    def cf_names(row):
        """Custom formats gained or lost by a choice, with their scores."""
        return ", ".join(f"'{n}' ({row['cf_scores'].get(n)})" for n in row["gained"] + row["lost"]) or "-"

    def explain_row(g, v):
        """The row of the score table for one value."""
        return next((r for r in rows[g] if r["value"] == v), None)
    for g, order, ban in (("codec", V.get("codec_order") or [], V.get("codec_ban", [])),
                          ("hdr", V.get("hdr_order") or [], V.get("hdr_ban", [])),
                          ("res", V.get("resolution_order") or [], V.get("resolution_ban", []))):
        for a_, b_ in zip(order, order[1:]):                       # you prefer a_ over b_
            ra, rb = explain_row(g, a_), explain_row(g, b_)
            if not ra or not rb:
                continue
            if ra["delta"] < rb["delta"]:
                add("warn", f"You prefer {a_} over {b_}, but {where} rates {a_} lower ({ra['delta']:+d} vs {rb['delta']:+d}). "
                            f"In {path_en}: raise the score of {cf_names(ra) if ra['gained'] else 'a format that recognises ' + a_} "
                            f"above {rb['delta']:+d}. Without this, {where} may replace your {a_} file with a {b_} one.",
                    f"Tu préfères {a_} à {b_}, mais {where} note {a_} plus bas ({ra['delta']:+d} contre {rb['delta']:+d}). "
                    f"Dans {path_fr} : monte le score de {cf_names(ra) if ra['gained'] else 'un format qui reconnaît ' + a_} "
                    f"au-dessus de {rb['delta']:+d}. Sinon {where} peut remplacer ton fichier {a_} par un fichier {b_}.")
            elif ra["delta"] == rb["delta"] == 0 and not ra["gained"] and not rb["gained"]:
                add("info", f"No custom format tells {a_} and {b_} apart, so {where} treats them the same; only Audiograft "
                            f"applies your preference. Optional: create custom formats for them in {where} > Settings > Custom Formats.",
                    f"Aucun format personnalisé ne distingue {a_} et {b_} : {where} les traite pareil, seul Audiograft "
                    f"applique ta préférence. Facultatif : crée des formats personnalisés pour eux dans {where} > Paramètres > Formats personnalisés.")
        for v in order:
            r = explain_row(g, v)
            if r and r["delta"] < 0:
                add("warn", f"{v} is accepted by your menu but lowers the {where} score by {-r['delta']} because of {cf_names(r)}. "
                            f"If you want to keep such files, set that score to 0 in {path_en}.",
                    f"{v} est accepté par ton menu mais baisse le score {where} de {-r['delta']} à cause de {cf_names(r)}. "
                    f"Pour garder de tels fichiers, mets ce score à 0 dans {path_fr}.")
        for v in ban:
            r = explain_row(g, v)
            if r and r["delta"] > 0:
                add("info", f"You banned {v} in Audiograft, but {where} gives it +{r['delta']} ({cf_names(r)}). Audiograft will "
                            f"never build such a file, yet {where} may fetch one by itself: consider lowering that score in {path_en}.",
                    f"Tu as banni {v} dans Audiograft, mais {where} lui donne +{r['delta']} ({cf_names(r)}). Audiograft n'en "
                    f"fabriquera jamais, mais {where} peut en télécharger de lui-même : pense à baisser ce score dans {path_fr}.")
    best_ed = max(rows.get("edition", []), key=lambda r: r["delta"], default=None)
    if best_ed and best_ed["delta"] > 0:
        add("info", f"{where} rates the '{best_ed['value']}' cut {best_ed['delta']:+d} compared with the theatrical cut "
                    f"({cf_names(best_ed)}): Audiograft will take that cut whenever the resulting file gets a higher total "
                    f"{where} score (it looks at the whole score, not only this one).",
            f"{where} note la version « {best_ed['value']} » à {best_ed['delta']:+d} par rapport à la version cinéma "
            f"({cf_names(best_ed)}) : Audiograft la prendra quand le fichier obtenu a un meilleur score {where} total "
            f"(il regarde le score au complet, pas seulement celui-ci).")
    for c in wished:
        r = explain_row("audio", c)
        if not r:
            continue
        if r["delta"] < 0:
            add("warn", f"You want {c} audio, but {where} lowers the score by {-r['delta']} for it ({cf_names(r)}). "
                        f"Set that score to a positive value in {path_en}.",
                f"Tu veux de l'audio {c}, mais {where} baisse le score de {-r['delta']} pour lui ({cf_names(r)}). "
                f"Mets ce score à une valeur positive dans {path_fr}.")
        elif r["delta"] == 0:
            add("info", f"You want {c} audio, but no custom format of this profile rewards it, so {where} cannot tell a file "
                        f"with {c} from one without. Optional: add a custom format for it and give it a positive score.",
                f"Tu veux de l'audio {c}, mais aucun format personnalisé de ce profil ne le récompense : {where} ne voit "
                f"pas la différence. Facultatif : ajoute un format personnalisé pour lui avec un score positif.")
    if best_menu and best_any and best_menu["score"] < best_any["score"]:
        add("info", f"The best score a file can reach under your menu is {best_menu['score']}; the profile alone would give "
                    f"up to {best_any['score']} ({best_any['title']}). The gap comes from your menu's choices, which is fine "
                    f"if you want it that way.",
            f"Le meilleur score possible avec ton menu est {best_menu['score']} ; le profil seul irait jusqu'à "
            f"{best_any['score']} ({best_any['title']}). L'écart vient des choix de ton menu, ce qui est normal si c'est voulu.")
    if best_menu and summary.get("min_score") and best_menu["score"] < summary["min_score"]:
        add("warn", f"No file made under your menu can reach this profile's minimum score ({summary['min_score']}); "
                    f"{where} would reject it. Lower the minimum or raise the scores in {path_en}.",
            f"Aucun fichier fait avec ton menu ne peut atteindre le score minimum du profil ({summary['min_score']}) ; "
            f"{where} le rejetterait. Baisse le minimum ou monte les scores dans {path_fr}.")
    if best_menu and summary.get("cutoff_score") and best_menu["score"] < summary["cutoff_score"] and summary.get("upgrade_allowed"):
        add("warn", f"The profile wants a custom-format score of {summary['cutoff_score']} before it stops looking for upgrades, "
                    f"but your menu can reach at most {best_menu['score']}: {where} will keep trying to replace your files. "
                    f"Lower the cutoff score or raise the scores in {path_en} (Audiograft's protection can also un-monitor titles).",
            f"Le profil veut un score de {summary['cutoff_score']} avant d'arrêter de chercher des améliorations, mais ton menu "
            f"ne peut dépasser {best_menu['score']} : {where} va continuer à vouloir remplacer tes fichiers. Baisse le score "
            f"de coupure ou monte les scores dans {path_fr} (la protection d'Audiograft peut aussi arrêter la surveillance).")
    if not advice:
        add("info", f"Your menu and this {where} profile agree: nothing to change.",
            f"Ton menu et ce profil {where} concordent : rien à changer.")
    return {"app": app, "profile": prof, "min_score": summary.get("min_score"), "cutoff_score": summary.get("cutoff_score"),
            "sample": item["title"], "reference": {"title": base_t, "score": ref[0]}, "groups": rows,
            "best_menu": best_menu, "best_any": best_any, "advice": advice, "parse_calls": sc.calls,
            "time": time.time()}


def cached(key, ttl=600):
    """A stored advice if it is younger than `ttl` seconds."""
    hit = _CACHE.get(key)
    return hit[1] if hit and time.time() - hit[0] < ttl else None


def store(key, value):
    """Store an advice."""
    _CACHE[key] = (time.time(), value)
