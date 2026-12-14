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

// Prune keeps the `keep` newest copies of a folder.
func Prune(dir string, keep int) {
	ents, err := os.ReadDir(dir)
	if err != nil || keep <= 0 {
		return
	}
	var names []string
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "audiograft-") && strings.HasSuffix(e.Name(), ".db") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names) // the date is in the name: oldest first
	for len(names) > keep {
		_ = os.Remove(filepath.Join(dir, names[0]))
		names = names[1:]
	}
}
