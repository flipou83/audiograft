"""The "To fix" group: why is a file there, and what can be done about it?

Every problem ends as a short English sentence in the file's note (written by process.py / finalize.py / scan.py).
`classify` reads that sentence and the status and answers:
  - kind     : the family of the problem (the page writes a plain explanation for each family),
  - actions  : the buttons to offer, best first (see web.py, route /api/fix, for what each one does),
  - auto     : whether Audiograft tries again by itself (and after how long, see AUTO_WAIT).
Nothing here touches the network or the disk: it only reads text, so it is easy to test.
"""
import re

# (kind, pattern on the note, status the rule is limited to). The first rule that matches wins.
RULES = [
    ("path", r"file not found|cannot open it|check path mapping|folder is shared", None),
    ("space", r"disk space|free disk", None),
    ("changed", r"changed since the plan", None),
    ("score", r"rated .* lower|would be rated", None),
    ("network", r"connection|timed out|timeout|refused|no answer|max retries|unreachable|name or service|http 5\d\d|bad gateway"
                r"|could not start the download|did not appear|did not show up|login|forbidden|unauthori[sz]ed", None),
    ("clients", r"downloads failed in a row|stalled|took too long|sabnzbd|qbittorrent|torrent disappeared|no video file|"
                r"not found in sabnzbd|episode not found inside", None),
    ("unsupported", r".*", "skipped"),
    ("nothing", r"no suitable|no better|nothing|no version|no combination|no release|not found|none of|every version", "no_source"),
    ("error", r".*", "failed"),
    ("nothing", r".*", "no_source"),
]

# The buttons offered for each kind (ids understood by /api/fix; "test", "logs" and "check_paths" also open a page).
ACTIONS = {
    "path": ["rescan", "check_paths", "remove"],
    "space": ["free_space", "retry"],
    "changed": ["retry"],
    "score": ["retry", "ignore"],
    "network": ["test", "retry"],
    "clients": ["test", "retry", "fresh"],
    "unsupported": ["scan", "ignore"],
    "nothing": ["retry", "fresh", "ignore"],
    "error": ["retry", "logs", "ignore"],
}

# Kinds that may go away by themselves, and how long to wait (seconds) before the first new try. The wait doubles at each
# new try (see worker._auto_retry) and Audiograft gives up after MAX_AUTO tries: the buttons are still there.
AUTO_WAIT = {"space": 900, "network": 600, "changed": 120, "clients": 1800, "error": 1800, "path": 3600}
MAX_AUTO = 3

PROBLEM_STATUSES = ("no_source", "failed", "skipped")


def classify(item):
    """-> {'kind', 'actions', 'auto', 'wait'} for a file in the "To fix" group (or None for any other file)."""
    st = item.get("status")
    if st not in PROBLEM_STATUSES:
        return None
    note = (item.get("note") or "").lower()
    kind = "error"
    for k, rx, only in RULES:
        if only and only != st:
            continue
        if re.search(rx, note):
            kind = k
            break
    wait = AUTO_WAIT.get(kind)
    return {"kind": kind, "actions": list(ACTIONS[kind]), "auto": wait is not None, "wait": wait}


def next_try(item, now):
    """When will Audiograft try this file again by itself? -> timestamp, or None (it will not, or it gave up)."""
    c = classify(item)
    tries = item.get("fail_count") or 0
    if not c or not c["auto"] or tries >= MAX_AUTO:
        return None
    return (item.get("updated") or now) + c["wait"] * (2 ** tries)
