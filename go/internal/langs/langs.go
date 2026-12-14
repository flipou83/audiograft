// Package langs normalises language codes: everything becomes ISO 639-2/T ("fre" -> "fra").
package langs

import "strings"

type entry struct{ t, b, a, name string }

// {639-2/T, 639-2/B, 639-1, english name}
var table = []entry{
	{"eng", "eng", "en", "english"}, {"fra", "fre", "fr", "french"}, {"deu", "ger", "de", "german"},
	{"spa", "spa", "es", "spanish"}, {"ita", "ita", "it", "italian"}, {"por", "por", "pt", "portuguese"},
	{"nld", "dut", "nl", "dutch"}, {"rus", "rus", "ru", "russian"}, {"jpn", "jpn", "ja", "japanese"},
	{"kor", "kor", "ko", "korean"}, {"zho", "chi", "zh", "chinese"}, {"ara", "ara", "ar", "arabic"},
	{"hin", "hin", "hi", "hindi"}, {"swe", "swe", "sv", "swedish"}, {"nor", "nor", "no", "norwegian"},
	{"dan", "dan", "da", "danish"}, {"fin", "fin", "fi", "finnish"}, {"pol", "pol", "pl", "polish"},
	{"tur", "tur", "tr", "turkish"}, {"heb", "heb", "he", "hebrew"}, {"ces", "cze", "cs", "czech"},
	{"hun", "hun", "hu", "hungarian"}, {"ell", "gre", "el", "greek"}, {"tha", "tha", "th", "thai"},
	{"ukr", "ukr", "uk", "ukrainian"}, {"ron", "rum", "ro", "romanian"}, {"vie", "vie", "vi", "vietnamese"},
	{"isl", "ice", "is", "icelandic"}, {"fas", "per", "fa", "persian"}, {"ind", "ind", "id", "indonesian"},
	{"cat", "cat", "ca", "catalan"}, {"tam", "tam", "ta", "tamil"}, {"tel", "tel", "te", "telugu"},
}

var byKey = map[string]string{}
var nameOf = map[string]string{}

func init() {
	for _, e := range table {
		for _, k := range []string{e.t, e.b, e.a, e.name} {
			byKey[k] = e.t
		}
		nameOf[e.t] = e.name
	}
}

// Norm returns an ISO 639-2/T code, or "und" when the value is unknown or empty.
func Norm(value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return "und"
	}
	v = strings.SplitN(v, "-", 2)[0]
	v = strings.SplitN(v, "_", 2)[0]
	switch v {
	case "", "und", "unknown", "mul", "zxx":
		return "und"
	}
	if t, ok := byKey[v]; ok {
		return t
	}
	return v
}

// Name is the readable, capitalised language name of a 3-letter code ("fra" -> "French").
func Name(code string) string {
	n := code
	if x, ok := nameOf[code]; ok {
		n = x
	}
	if n == "" {
		return n
	}
	return strings.ToUpper(n[:1]) + strings.ToLower(n[1:])
}
