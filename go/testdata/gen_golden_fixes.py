"""Reference answers of fixes.classify / next_try for the Go port. Run from the repository root."""
import gzip, json, random, sys
sys.path.insert(0, ".")
from audiograft import fixes
random.seed(7)
words = ["file not found", "check path mapping", "disk space", "changed since the plan", "rated 3 lower", "connection refused", "timed out",
         "http 503", "stalled", "sabnzbd", "no video file", "nothing", "no suitable version", "verification failed", "Login failed",
         "random words", "", "every version", "episode not found inside the season pack", "none of them", "Forbidden", "free disk"]
cases = []
for _ in range(3000):
    note = " ".join(random.choice(words) for _ in range(random.randint(0, 3)))
    if random.random() < .3:
        note = note.upper()
    it = {"status": random.choice(["no_source", "failed", "skipped", "wanted", "done"]), "note": note,
          "fail_count": random.randint(0, 4), "updated": random.choice([0, None, 1000.5, 123456.25])}
    now = 5000.0
    c = fixes.classify(it)
    cases.append({"item": it, "now": now, "classify": c, "next": fixes.next_try(it, now)})
json.dump(cases, open("go/internal/engine/testdata/golden_fixes.json", "w"))
print(len(cases))
