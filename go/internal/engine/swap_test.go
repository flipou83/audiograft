package engine

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/flipou83/audiograft/internal/config"
)

// Improving the same film twice with "keep a backup" must keep the real original.
func TestSecondSwapDoesNotOverwriteTheOriginalBackup(t *testing.T) {
	c, dir := newTestCtx(t)
	bdir := filepath.Join(dir, "backups")
	cfg := config.Map{"after": config.Map{"keep_backup": true, "backup_dir": bdir}}
	target := filepath.Join(dir, "Film.mkv")
	write(t, target, "ORIGINAL")
	for _, v := range []string{"FIRST", "SECOND"} {
		write(t, target+".new", v)
		if _, err := c.replace("radarr:1", target, target+".new", cfg, "", false); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, filepath.Join(bdir, "radarr:1-Film.mkv.1")); got != "ORIGINAL" {
		t.Fatalf("original lost: %q", got)
	}
	if read(t, target) != "SECOND" || read(t, filepath.Join(bdir, "radarr:1-Film.mkv")) != "FIRST" {
		t.Fatal("wrong files")
	}
}

func TestCopyKeepsTheOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("changing owners needs root")
	}
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	write(t, src, "x")
	if err := os.Chown(src, 568, 568); err != nil {
		t.Skip(err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if st := fi.Sys().(*syscall.Stat_t); st.Uid != 568 || st.Gid != 568 {
		t.Fatalf("owner lost: %d:%d", st.Uid, st.Gid)
	}
}

// Subtitles and posters left behind must not hide that the film itself is missing.
func TestRecoveryIsNotFooledBySidecarFiles(t *testing.T) {
	c, dir := newTestCtx(t)
	target := filepath.Join(dir, "lib", "Film (2000)", "Film (2000).mkv")
	c.DB.UpsertItem("radarr:1", F{"app": "radarr", "title": "Film", "path": target})
	write(t, target+".audiograft-old", "ORIGINAL")
	write(t, filepath.Join(filepath.Dir(target), "Film (2000).fr.srt"), "subtitles")
	if n := c.RecoverInterruptedSwaps(); n != 1 || read(t, target) != "ORIGINAL" {
		t.Fatalf("the original was not put back (%d)", n)
	}
	write(t, target+".audiograft-old", "leftover")
	c.RecoverInterruptedSwaps()
	if exists(target+".audiograft-old") || read(t, target) != "ORIGINAL" {
		t.Fatal("the leftover of a finished swap must go, the film must stay")
	}
}
