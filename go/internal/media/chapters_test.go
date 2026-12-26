package media

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestChapterTitles(t *testing.T) {
	for in, want := range map[string]string{"Chapter 01": "", "Chapitre 3": "", "00:12:40.120": "", "(00:12:40.120)": "", "12": "", "Kapitel 4": "", "": "", "Scene 5.": "",
		"Chapter 3: The Escape": "The Escape", "The Escape": "The Escape", "Mix": "Mix", "00:10:00.000 The Bank": "The Bank", "Part of the plan": "Part of the plan", "Chapter XII": "", "2001": "2001", "Scenes from a marriage": "Scenes from a marriage", "第3章": ""} {
		if got := ChapterTitle(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	if Titled([]Chapter{{0, "Heat"}, {300, "Heat"}, {600, "Heat"}, {900, "Heat"}}) {
		t.Error("the name of the film on every mark is no title")
	}
}

func TestChaptersInAFile(t *testing.T) {
	dir := t.TempDir()
	f, x := filepath.Join(dir, "a.mkv"), filepath.Join(dir, "c.xml")
	if out, err := exec.Command(Exe("ffmpeg"), "-v", "error", "-f", "lavfi", "-i", "testsrc=s=64x64:d=20:r=10", "-c:v", "mpeg4", f).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	want := []Chapter{{0, "Début & fin <1>"}, {5.5, "L'évasion"}, {12, "日本"}}
	_ = os.WriteFile(x, ChaptersXML(want, "fre"), 0o600)
	if err := SetChapters(f, x); err != nil {
		t.Fatal(err)
	}
	got, err := Chapters(f)
	if err != nil || len(got) != 3 {
		t.Fatal(got, err)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%v, want %v", got[i], want[i])
		}
	}
	if err := SetChapters(filepath.Join(dir, "none.mkv"), x); err == nil || !strings.Contains(err.Error(), "mkvpropedit") {
		t.Error(err)
	}
}
