// Package backup keeps dated copies of the database, so that a disk error or a mistake never loses the history.
package backup

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Copier makes one consistent copy of the database at the given path.
type Copier interface{ Backup(dest string) error }

// Make writes <dir>/audiograft-YYYYMMDD-HHMMSS.db and deletes the oldest copies beyond `keep`. Returns the new file.
func Make(db Copier, dir string, keep int, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, "audiograft-"+now.Format("20060102-150405")+".db")
	tmp := dest + ".part"
	if old, err := filepath.Glob(filepath.Join(dir, "audiograft-*.db.part*")); err == nil {
		for _, f := range old { // left by a copy that a restart or a power cut interrupted
			_ = os.Remove(f)
		}
	}
	if err := db.Backup(tmp); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("backup: %w", err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		return "", err
	}
	Prune(dir, keep)
	return dest, nil
}

// Prune keeps the newest copy of each of the last `keep` days, one per week for the four weeks before, and the two
// newest whatever their day. Counting files only would let a day of restarts push out every older copy.
func Prune(dir string, keep int) {
	ents, err := os.ReadDir(dir)
	if err != nil || keep <= 0 {
		return
	}
	var names []string
	for _, e := range ents {
		if _, ok := dateOf(e.Name()); ok {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names))) // the date is in the name: newest first
	days, weeks := map[string]bool{}, map[string]bool{}
	for i, n := range names {
		at, _ := dateOf(n)
		day := at.Format("20060102")
		y, w := at.ISOWeek()
		week := fmt.Sprint(y, "-", w)
		switch {
		case days[day] && i >= 2: // another copy of the same day
		case i < 2 || len(days) < keep:
			days[day], weeks[week] = true, true
			continue
		case !weeks[week] && len(weeks) < 4+keep/7+1:
			weeks[week] = true
			continue
		}
		_ = os.Remove(filepath.Join(dir, n))
		_ = os.Remove(filepath.Join(dir, strings.TrimSuffix(n, ".db")+".settings.json"))
	}
}

func dateOf(name string) (time.Time, bool) {
	s, ok := strings.CutPrefix(name, "audiograft-")
	if !ok || !strings.HasSuffix(s, ".db") {
		return time.Time{}, false
	}
	t, err := time.ParseInLocation("20060102-150405", strings.TrimSuffix(s, ".db"), time.Local)
	return t, err == nil
}

// Newest is the date of the latest copy (zero = none).
func Newest(dir string) time.Time {
	var best time.Time
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if t, ok := dateOf(e.Name()); ok && t.After(best) {
			best = t
		}
	}
	return best
}

// WithSettings puts a copy of the settings beside a copy of the database (they hold keys: only the owner may read it).
func WithSettings(copyOfDB, settings string) {
	if b, err := os.ReadFile(settings); err == nil {
		_ = os.WriteFile(strings.TrimSuffix(copyOfDB, ".db")+".settings.json", b, 0o600)
	}
}
