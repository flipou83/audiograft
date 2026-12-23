package media

import (
	"encoding/json"
	"reflect"
)

// Summary is the description of a file as JSON, without its path (for the page and the database).
func (i *Info) Summary() json.RawMessage {
	c := *i
	c.Path = ""
	b, _ := json.Marshal(c)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	delete(m, "path")
	b, _ = json.Marshal(m)
	return b
}

// VideoSignature is what must not change when a file is rebuilt: format, colour, Dolby Vision, HDR10+.
func VideoSignature(v *Video) map[string]any {
	if v == nil {
		return map[string]any{}
	}
	// FEL/MEL is something we read about the layer, not a property that a rebuild could change on its own: the layer
	// itself is covered by the other fields, and a tool that fails once must not look like a changed picture
	dv := v.DV
	if dv != nil {
		c := *dv
		c.ELType = ""
		dv = &c
	}
	return map[string]any{"codec": v.Codec, "width": v.Width, "height": v.Height, "pix_fmt": v.PixFmt, "transfer": v.Transfer,
		"primaries": v.Primaries, "space": v.Space, "dv": dv, "dv_frames": v.DVFrames, "hdr10plus": v.HDR10Plus}
}

// SameVideo says whether two video signatures are equal.
func SameVideo(a, b *Video) bool { return reflect.DeepEqual(VideoSignature(a), VideoSignature(b)) }
