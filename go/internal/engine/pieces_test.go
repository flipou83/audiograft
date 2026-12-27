//go:build cgo

package engine

import (
	"fmt"
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func TestThePiecesOfAPlan(t *testing.T) {
	tr := func(cls, lang, title string) media.AudioTrack {
		return media.AudioTrack{Cls: cls, Lang: lang, Title: title, Channels: 2}
	}
	mine := []media.AudioTrack{tr("ac3", "eng", ""), tr("ac3", "fra", "VFQ"), tr("aac", "eng", "Commentary by the director"), tr("ac3", "spa", "")}
	files := map[string][]media.AudioTrack{"existing": mine, "a": {tr("aac", "eng", ""), tr("dtshd_ma", "eng", "")}, "b": {tr("ddp", "eng", "")}}
	tracksOf := func(id string) []media.AudioTrack { return files[id] }
	name := func(id string) string { return "R." + id }
	cur := &media.Info{Video: &media.Video{Codec: "hevc", Res: "2160p"}, Audio: mine}
	say := func(l []PlanPart) string {
		var out []string
		for _, p := range l {
			w := "video"
			if p.Audio != nil {
				w = fmt.Sprint(p.Audio.Cls, " ", p.Audio.Lang)
				if p.Audio.Quebec {
					w += " Q"
				}
			}
			out = append(out, strings.TrimSpace(p.Act+" "+w+" "+p.From+p.Why))
		}
		return strings.Join(out, "; ")
	}
	d := func(id string, o ...int) PlanDonor {
		x := PlanDonor{ID: id}
		for _, n := range o {
			x.Tracks = append(x.Tracks, PlanTrack{Ordinal: n})
		}
		return x
	}
	got := say(planParts(cur, cur, "existing", []int{1}, []PlanDonor{d("a", 1), d("b", 0)}, tracksOf, name))
	want := "kept video; kept ac3 fra Q; removed ac3 eng better; removed aac eng commentary; removed ac3 spa language; added dtshd_ma eng R.a; added ddp eng R.b"
	if got != want {
		t.Errorf("your picture stays:\n%s\n%s", got, want)
	}
	base := &media.Info{Video: &media.Video{Codec: "av1", Res: "2160p"}, Audio: files["a"]}
	got = say(planParts(cur, base, "a", []int{1}, []PlanDonor{d("existing", 1)}, tracksOf, name))
	want = "kept ac3 fra Q; removed video better; removed ac3 eng better; removed aac eng commentary; removed ac3 spa language; added video R.a; added dtshd_ma eng R.a"
	if got != want {
		t.Errorf("another picture:\n%s\n%s", got, want)
	}
}
