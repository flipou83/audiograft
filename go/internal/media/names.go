package media

import (
	"strings"

	"github.com/flipou83/audiograft/internal/langs"
)

var frenchLang = map[string]string{"eng": "Anglais", "fre": "Français", "fra": "Français", "jpn": "Japonais", "spa": "Espagnol",
	"ger": "Allemand", "deu": "Allemand", "ita": "Italien", "chi": "Chinois", "zho": "Chinois", "kor": "Coréen", "rus": "Russe",
	"por": "Portugais", "hin": "Hindi", "dut": "Néerlandais", "nld": "Néerlandais", "swe": "Suédois", "nor": "Norvégien",
	"dan": "Danois", "fin": "Finnois", "pol": "Polonais", "cze": "Tchèque", "ces": "Tchèque", "hun": "Hongrois",
	"tha": "Thaï", "tur": "Turc", "ara": "Arabe", "heb": "Hébreu", "ukr": "Ukrainien", "vie": "Vietnamien"}

// StandardName is the name written on every audio track of a file that is built: language, codec (with Atmos or
// DTS:X when there), channels ("Anglais TrueHD Atmos 7.1"). A commentary or description track keeps saying so.
func (t AudioTrack) StandardName() string {
	lang, ok := frenchLang[t.Lang]
	if !ok {
		if t.Lang == "" || t.Lang == "und" {
			lang = "Langue inconnue"
		} else {
			lang = langs.Name(t.Lang)
		}
	}
	codec := t.Cls
	if p, ok := Pretty[t.Cls]; ok {
		codec = p
	}
	name := lang + " " + codec
	if t.Channels != 0 {
		name += " " + Layout(t.Channels)
	}
	low := strings.ToLower(t.Title)
	switch {
	case strings.Contains(low, "comment"):
		name += " (commentaire)"
	case strings.Contains(low, "descri"):
		name += " (audiodescription)"
	}
	return strings.TrimSpace(name)
}
