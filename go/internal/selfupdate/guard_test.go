package selfupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutoTriedAndBootCounter(t *testing.T) {
	d := t.TempDir()
	if AutoTried(d) != "" {
		t.Fatal("nothing tried yet")
	}
	SetAutoTried(d, "v52")
	if AutoTried(d) != "v52" {
		t.Fatal(AutoTried(d))
	}
	_ = os.MkdirAll(Dir(d), 0o755)
	if bootCount(d) != 0 {
		t.Fatal("no boots yet")
	}
	_ = os.WriteFile(bootFile(d), []byte("2"), 0o644)
	if bootCount(d) != 2 {
		t.Fatal(bootCount(d))
	}
	MarkHealthy(d)
	if bootCount(d) != 0 {
		t.Fatal("a healthy start clears the counter")
	}
}

func TestACrashLoopingUpdateIsPutAside(t *testing.T) {
	d := t.TempDir()
	dir := Dir(d)
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "BASE"), []byte("img"), 0o644)
	_ = os.WriteFile(Bin(d), []byte("bad"), 0o755)
	_ = os.WriteFile(Bin(d)+".old", []byte("good"), 0o755)
	_ = os.WriteFile(bootFile(d), []byte("3"), 0o644)
	t.Setenv(EnvOverlay, "0")
	HandOver(d, "img") // cannot exec a fake file: it returns, but the swap must have happened first
	b, _ := os.ReadFile(Bin(d))
	if string(b) != "good" {
		t.Fatalf("the previous program must be back, got %q", b)
	}
	// without a previous program the downloaded copy is simply removed
	_ = os.WriteFile(Bin(d), []byte("bad"), 0o755)
	_ = os.Remove(Bin(d) + ".old")
	_ = os.WriteFile(bootFile(d), []byte("3"), 0o644)
	HandOver(d, "img")
	if HasOverlay(d) {
		t.Fatal("the bad copy must be removed")
	}
}

func TestNeverBackByItself(t *testing.T) {
	for _, x := range []struct {
		a, b string
		want bool
	}{{"1.85", "1.86", true}, {"1.86", "1.85", false}, {"1.99", "1.100", true}, {"1.100", "1.99", false}, {"1.86-abc1234", "1.86", false}, {"1.85-abc1234", "1.86", true},
		{"2026-12-15-abc", "1.86", false}, {"1.9", "2.0", true}, {"x", "1.2", false}} {
		if older(x.a, x.b) != x.want {
			t.Errorf("%s before %s: %v", x.a, x.b, !x.want)
		}
	}
}

// The starts of the program before must not count against the one just installed.
func TestInstallForgetsTheEarlierStarts(t *testing.T) {
	dir := t.TempDir()
	fakeGitHub(t, "#!/bin/sh\necho 2026-12-15-abc1234\n")
	if _, err := Install(dir, "image-1"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bootFile(dir), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(dir, "image-1"); err != nil {
		t.Fatal(err)
	}
	if n := bootCount(dir); n != 0 {
		t.Fatalf("still %d starts counted", n)
	}
}
