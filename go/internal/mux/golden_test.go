package mux

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func useFake(t *testing.T) {
	t.Helper()
	bin, _ := filepath.Abs("testdata/bin")
	// files uploaded through the GitHub web page lose their "executable" mark: put it back
	if ents, err := os.ReadDir(bin); err == nil {
		for _, e := range ents {
			_ = os.Chmod(filepath.Join(bin, e.Name()), 0o755)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := media.ToolDir
	media.ToolDir = ""
	t.Cleanup(func() { media.ToolDir = old })
}

type gDonor struct {
	Path    string    `json:"path"`
	IDs     []int     `json:"ids"`
	DelayMs []float64 `json:"delay_ms"`
	Scale   *[2]int   `json:"scale"`
	Lang    []string  `json:"lang"`
	Name    []string  `json:"name"`
}

func TestCommandsMatchPython(t *testing.T) {
	useFake(t)
	b, err := os.ReadFile("testdata/golden_mux.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Spec struct {
			Out     string            `json:"out"`
			Base    string            `json:"base"`
			Keep    []int             `json:"keep"`
			KeepAll bool              `json:"keep_all"`
			Donors  []gDonor          `json:"donors"`
			Order   [][2]int          `json:"order"`
			Names   map[string]string `json:"names"`
		} `json:"spec"`
		Cmd []string `json:"cmd"`
	}
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	withOrder, withScale, withNames := 0, 0, 0
	for i, c := range cases {
		s := Spec{Out: c.Spec.Out, Base: c.Spec.Base, BaseKeep: c.Spec.Keep, KeepAll: c.Spec.KeepAll, Order: c.Spec.Order}
		for _, d := range c.Spec.Donors {
			s.Donors = append(s.Donors, Donor{Path: d.Path, IDs: d.IDs, DelayMs: d.DelayMs, Scale: d.Scale, Lang: d.Lang, Name: d.Name})
			if d.Scale != nil {
				withScale++
			}
		}
		if c.Spec.Names != nil {
			s.BaseNames = map[int]string{}
			for k, v := range c.Spec.Names {
				n := 0
				for _, ch := range k {
					n = n*10 + int(ch-'0')
				}
				s.BaseNames[n] = v
			}
			withNames++
		}
		if len(s.Order) > 0 {
			withOrder++
		}
		got, err := BuildCommand(s)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		for k := 1; k+1 < len(c.Cmd); k++ { // the old Python sent an empty "--audio-tracks" (a bug mkvmerge refuses): now "--no-audio"
			if c.Cmd[k] == "--audio-tracks" && c.Cmd[k+1] == "" {
				c.Cmd = append(c.Cmd[:k], append([]string{"--no-audio"}, c.Cmd[k+2:]...)...)
			}
		}
		if len(s.Order) > 0 && s.Order[0][0] > 0 {
			// intended difference: the best track comes from a donor and is now the default one, instead of an old one
			at := slices.Index(c.Cmd, s.Base)
			var ins []string
			for _, o := range s.Order {
				if o[0] == 0 {
					ins = append(ins, "--default-track-flag", fmt.Sprintf("%d:0", o[1]))
				}
			}
			c.Cmd = slices.Insert(c.Cmd, at, ins...)
			donor, first := slices.Index(c.Cmd, s.Donors[s.Order[0][0]-1].Path), fmt.Sprintf("%d:0", s.Order[0][1])
			for k := donor - 1; k > 0 && !strings.HasPrefix(c.Cmd[k], "/dl/") && c.Cmd[k] != s.Base; k-- {
				if c.Cmd[k-1] == "--default-track-flag" && c.Cmd[k] == first {
					c.Cmd[k] = fmt.Sprintf("%d:1", s.Order[0][1])
					break
				}
			}
		}
		if !reflect.DeepEqual(got[1:], c.Cmd[1:]) { // [0] is the tool's full path, which differs by machine
			t.Fatalf("case %d differs:\n go     %q\n python %q", i, got[1:], c.Cmd[1:])
		}
	}
	if withOrder < 100 || withScale < 50 || withNames < 100 {
		t.Fatalf("golden data too poor: %d order, %d scale, %d names", withOrder, withScale, withNames)
	}
}

func TestOutOfRangeAndBrokenFile(t *testing.T) {
	useFake(t)
	if _, err := BuildCommand(Spec{Out: "o.mkv", Base: "/m/base.mkv", BaseKeep: []int{7}}); err == nil {
		t.Fatal("a track number that does not exist must be an error, not a crash")
	}
	_, err := AudioIDs("/m/broken.mkv")
	if err == nil || !errors.Is(err, ErrMux) {
		t.Fatalf("exit code 2 must be a mux error: %v", err)
	}
}

func TestRunProgressWarningsAndErrors(t *testing.T) {
	useFake(t)
	exe := media.Exe("mkvmerge")
	var seen []int
	code, warns, err := Run([]string{exe, "-o", "x.mkv"}, func(p int) { seen = append(seen, p) })
	if err != nil || code != 0 || len(warns) != 0 || !reflect.DeepEqual(seen, []int{10, 100}) {
		t.Fatalf("ok run: %d %v %v %v", code, warns, err, seen)
	}
	code, warns, err = Run([]string{exe, "WARN"}, nil)
	if err != nil || code != 1 || len(warns) != 1 || !strings.Contains(warns[0], "something odd") {
		t.Fatalf("warning run: %d %v %v", code, warns, err)
	}
	_, _, err = Run([]string{exe, "FAIL"}, nil)
	if err == nil || !errors.Is(err, ErrMux) || !strings.Contains(err.Error(), "no space left | Error: giving up") {
		t.Fatalf("failing run: %v", err)
	}
	if _, _, err = Run([]string{"/no/such/tool"}, nil); err == nil {
		t.Fatal("a missing tool must be an error")
	}
}

// A base file whose sound is all dropped (the donors bring everything) must not give an empty "--audio-tracks".
func TestNoBaseSoundGivesNoAudioFlag(t *testing.T) {
	useFake(t)
	cmd, err := BuildCommand(Spec{Out: "o.mkv", Base: "/m/base.mkv", BaseKeep: []int{}})
	if err != nil {
		t.Fatal(err)
	}
	has := func(x string) bool {
		for _, a := range cmd {
			if a == x {
				return true
			}
		}
		return false
	}
	if !has("--no-audio") || has("--audio-tracks") {
		t.Fatalf("got %q", cmd)
	}
}
