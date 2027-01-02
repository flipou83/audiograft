//go:build cgo

package engine

import (
	"os/exec"
	"runtime"
	"testing"
	"time"
)

// The processor taken by what this program has started is ours, also once that program is over; the rest is not.
func TestOursOfTheProcessor(t *testing.T) {
	look := func() (s rawSample) { readCPU(&s); readOurs(&s); return }
	a := look()
	if a.ours <= 0 {
		t.Fatal("nothing read")
	}
	if out, err := exec.Command("nice", "-n", "1", "sh", "-c", "sh -c 'i=0; while [ $i -lt 1500000 ]; do i=$((i+1)); done'").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	b := look()
	if d := b.ours - a.ours; d < 20 {
		t.Fatalf("the work of a program that is over is lost: %v", d)
	}
	if v := oursOf(b, a, 100); v <= 0 || v > 100 {
		t.Fatal(v)
	}
	if v := oursOf(rawSample{busy: 200, idle: 200, ours: 190}, rawSample{busy: 100, idle: 100, ours: 100}, 40); v != 40 {
		t.Fatal("never more than the whole:", v)
	}
	// somebody else's work is not ours
	p := exec.Command("sh", "-c", "setsid sh -c 'i=0; while [ $i -lt 1500000 ]; do i=$((i+1)); done' >/dev/null 2>&1 &")
	c := look()
	if err := p.Run(); err != nil {
		t.Skip(err)
	}
	time.Sleep(700 * time.Millisecond)
	d := look()
	if runtime.NumCPU() > 0 && d.ours-c.ours > (d.busy-c.busy)/2+10 {
		t.Errorf("the orphan counts as ours: %v of %v", d.ours-c.ours, d.busy-c.busy)
	}
}

// Each computer shows what it does: under the title of the film and the step it is at, not the name of a file.
func TestWorksNow(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &c.farm
	f.ready(c)
	for _, k := range []string{"a", "b", "w"} {
		c.DB.UpsertItem(k, F{"app": "radarr", "title": "Film " + k, "path": "/l/" + k + ".mkv", "size": 1000000000, "status": "running"})
	}
	c.startRail("a", StoredPlan{Base: railBase("x")}, nil, "/d/a.mkv", "/l/.tmp-a.mkv")
	c.Step("a", "Verifying the result", 10)
	c.startRail("b", StoredPlan{Base: railBase("x")}, nil, "/d/b.mkv")
	c.Step("b", "Replacing the file", 95)
	c.startRail("w", StoredPlan{Base: railBase("x")}, nil, "/d/w.mkv")
	c.Step("w", "Waiting for the assembly: number 1 of 2", 0)
	f.nodes["attic"] = &farmNode{name: "attic", boot: "1", at: time.Now(), load: FarmLoad{CPU: 90, Ours: 20}}
	f.runs["1"] = &farmRun{ID: "1", Name: "proof", Where: "attic", File: ".tmp-a.mkv", files: []string{"/l/.tmp-a.mkv"}}
	f.runs["2"] = &farmRun{ID: "2", Name: "video", Where: "attic", Chip: true, Care: true, Pct: 63, File: "Z (1989) [x].mkv", files: []string{"/l/z.mkv"}}
	f.runs["3"] = &farmRun{ID: "3", Name: "glue", Wait: true, File: "b", files: []string{"/d/none.mkv"}}
	w := c.worksNow()
	if l := w["attic"]; len(l) != 2 || l[0].ID != "video" || l[0].Title != "Film a" || l[0].Chip || !l[1].Chip || !l[1].Care || l[1].Pct != 63 {
		t.Errorf("attic: %+v", l)
	}
	if l := w[""]; len(l) != 1 || l[0].Title != "Film b" || l[0].ID != "place" {
		t.Errorf("here: %+v", l)
	}
	if _, h := c.helpers(w); len(h) != 1 || h[0].CPUOurs != 20 || !h[0].GPUOurs || len(h[0].Works) != 2 {
		t.Errorf("%+v", h)
	}
}
