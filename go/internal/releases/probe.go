package releases

import (
	"fmt"
	"sort"
	"strings"

	"github.com/flipou83/audiograft/internal/media"
)

// ApplyProbe replaces guessed values by what the file header (or the whole file, when full) really says.
func ApplyProbe(v View, mi *media.Info, full bool) View {
	out := v
	if pv := mi.Video; pv != nil {
		hdr := ""
		if full || pv.HDR == "dv" || pv.HDR == "dv_hdr10plus" || pv.HDR == "hdr10" || pv.HDR == "hlg" {
			hdr = pv.HDR
		}
		g := v.Video
		if pv.Codec != "" {
			g.Codec = pv.Codec
		}
		if pv.Res != "" {
			g.Res = pv.Res
		}
		if hdr != "" {
			g.HDR = hdr
		}
		if pv.DV != nil {
			if pv.DV.Profile != nil {
				g.DVProfile = *pv.DV.Profile
			}
		}
		k := pv.Kbps
		g.Kbps, g.Exact, g.Source = &k, pv.Exact, "probe"
		out.Video = g
	}
	guessed := map[string]bool{}
	for _, a := range v.Audio {
		guessed[a.Cls] = true
	}
	var tracks []media.AudioTrack
	for _, t := range mi.Audio {
		d := t
		if !full && (t.Cls == "truehd" || t.Cls == "ddp") && guessed[t.Cls+"_atmos"] {
			// the header cannot show Atmos: keep the name-based claim when the codec family matches
			d.Cls = t.Cls + "_atmos"
			d.Features = media.FeaturesOf(d.Cls)
			sort.Strings(d.Features)
			d.Confirmed = false
		} else {
			d.Confirmed = true
		}
		tracks = append(tracks, d)
	}
	if len(tracks) > 0 {
		out.Audio = tracks
	}
	out.Probed = 1
	if full {
		out.Probed, out.Length = 2, mi.Duration
	}
	return out
}

// Mismatch is what the release NAME claimed and the downloaded FILE really contains, when they differ.
func Mismatch(byName, measured View) []string {
	var out []string
	for _, f := range []struct{ label, a, b string }{
		{"video codec", byName.Video.Codec, measured.Video.Codec},
		{"resolution", byName.Video.Res, measured.Video.Res},
		{"HDR", byName.Video.HDR, measured.Video.HDR}} {
		if f.a != "" && f.b != "" && f.a != f.b {
			out = append(out, fmt.Sprintf("%s: name says %s, file has %s", f.label, f.a, f.b))
		}
	}
	set := func(v View) map[string]bool {
		m := map[string]bool{}
		for _, a := range v.Audio {
			if a.Cls != "" {
				m[a.Cls] = true
			}
		}
		return m
	}
	diff := func(a, b map[string]bool) []string {
		var l []string
		for k := range a {
			if !b[k] {
				l = append(l, k)
			}
		}
		sort.Strings(l)
		return l
	}
	na, ma := set(byName), set(measured)
	if len(na) > 0 && len(ma) > 0 {
		if d := diff(na, ma); len(d) > 0 {
			out = append(out, "audio in the name but not in the file: "+strings.Join(d, ", "))
		}
		if d := diff(ma, na); len(d) > 0 {
			out = append(out, "audio in the file but not in the name: "+strings.Join(d, ", "))
		}
	}
	return out
}
