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
