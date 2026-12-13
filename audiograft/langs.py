"""Language code normalisation (everything becomes ISO 639-2/T, e.g. 'fre' -> 'fra')."""

# (639-2/T, 639-2/B, 639-1, english name)
_LANGS = [
    ("eng", "eng", "en", "english"), ("fra", "fre", "fr", "french"), ("deu", "ger", "de", "german"),
    ("spa", "spa", "es", "spanish"), ("ita", "ita", "it", "italian"), ("por", "por", "pt", "portuguese"),
    ("nld", "dut", "nl", "dutch"), ("rus", "rus", "ru", "russian"), ("jpn", "jpn", "ja", "japanese"),
    ("kor", "kor", "ko", "korean"), ("zho", "chi", "zh", "chinese"), ("ara", "ara", "ar", "arabic"),
    ("hin", "hin", "hi", "hindi"), ("swe", "swe", "sv", "swedish"), ("nor", "nor", "no", "norwegian"),
    ("dan", "dan", "da", "danish"), ("fin", "fin", "fi", "finnish"), ("pol", "pol", "pl", "polish"),
    ("tur", "tur", "tr", "turkish"), ("heb", "heb", "he", "hebrew"), ("ces", "cze", "cs", "czech"),
    ("hun", "hun", "hu", "hungarian"), ("ell", "gre", "el", "greek"), ("tha", "tha", "th", "thai"),
    ("ukr", "ukr", "uk", "ukrainian"), ("ron", "rum", "ro", "romanian"), ("vie", "vie", "vi", "vietnamese"),
    ("isl", "ice", "is", "icelandic"), ("fas", "per", "fa", "persian"), ("ind", "ind", "id", "indonesian"),
    ("cat", "cat", "ca", "catalan"), ("tam", "tam", "ta", "tamil"), ("tel", "tel", "te", "telugu"),
]

_MAP = {}
for t, b, a, n in _LANGS:
    for k in (t, b, a, n):
        _MAP[k] = t
_NAME = {t: n for t, _, _, n in _LANGS}


def norm(value):
    """Return an ISO 639-2/T code, or 'und' when unknown/empty."""
    if not value:
        return "und"
    v = str(value).strip().lower().split("-")[0].split("_")[0]
    if v in ("", "und", "unknown", "mul", "zxx"):
        return "und"
    return _MAP.get(v, v)


def name(code):
    """Readable language name from its 3-letter code."""
    return _NAME.get(code, code).capitalize()
