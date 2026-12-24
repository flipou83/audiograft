package mux

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The container has no language setting (Dockerfile.go sets none): mkvmerge must still open a name with an accent.
func TestAccents(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	p := filepath.Join(t.TempDir(), "Le Fabuleux Destin d'Amélie Poulain.mkv")
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "sine=d=1", "-c:a", "ac3", p).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	cmd, err := BuildCommand(Spec{Out: p + ".audiograft-tmp", Base: p, KeepAll: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := Run(cmd, nil); err != nil {
		t.Fatalf("the film cannot be assembled: %v", err)
	}
}

// Same thing when only the library folder has an accent: the new film is written under a cut name that nobody cleans.
func TestAccentInTheLibraryPath(t *testing.T) {
	if _, err := exec.LookPath("mkvmerge"); err != nil {
		t.Skip("no mkvmerge")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "download.mkv")
	if out, err := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "sine=d=1", "-c:a", "ac3", src).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	want := filepath.Join(dir, "Amélie.mkv.audiograft-tmp")
	cmd, _ := BuildCommand(Spec{Out: want, Base: src, KeepAll: true})
	_, _, err := Run(cmd, nil)
	ents, _ := os.ReadDir(dir)
	var n []string
	for _, e := range ents {
		n = append(n, e.Name())
	}
	if _, e := os.Stat(want); e != nil {
		t.Fatalf("mkvmerge says %v, but the file is not where it was asked; the folder holds %q", err, n)
	}
}

// mkvmerge killed (no memory left, container stopping) is not a success.
func TestKilledMkvmergeIsReportedAsSuccess(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mkvmerge")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho '#GUI#progress 40%'\nkill -9 $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, warns, err := Run([]string{p}, nil)
	if err == nil {
		t.Errorf("killed at 40%%: Run answers code=%d warnings=%v error=nil", code, warns)
	}
}
