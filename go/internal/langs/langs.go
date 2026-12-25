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
	{"bul", "bul", "bg", "bulgarian"}, {"slk", "slo", "sk", "slovak"}, {"hrv", "scr", "hr", "croatian"},
	{"srp", "scc", "sr", "serbian"}, {"bos", "bos", "bs", "bosnian"}, {"slv", "slv", "sl", "slovenian"},
	{"est", "est", "et", "estonian"}, {"lav", "lav", "lv", "latvian"}, {"lit", "lit", "lt", "lithuanian"},
	{"ben", "ben", "bn", "bengali"}, {"mal", "mal", "ml", "malayalam"}, {"kan", "kan", "kn", "kannada"},
	{"mar", "mar", "mr", "marathi"}, {"pan", "pan", "pa", "punjabi"}, {"guj", "guj", "gu", "gujarati"},
	{"tgl", "tgl", "tl", "tagalog"}, {"urd", "urd", "ur", "urdu"}, {"kat", "geo", "ka", "georgian"},
	{"mkd", "mac", "mk", "macedonian"}, {"sqi", "alb", "sq", "albanian"}, {"hye", "arm", "hy", "armenian"},
	{"aze", "aze", "az", "azerbaijani"}, {"kaz", "kaz", "kk", "kazakh"}, {"mon", "mon", "mn", "mongolian"},
	{"msa", "may", "ms", "malay"}, {"afr", "afr", "af", "afrikaans"}, {"eus", "baq", "eu", "basque"},
	{"glg", "glg", "gl", "galician"}, {"lat", "lat", "la", "latin"}, {"gle", "gle", "ga", "irish"},
	{"cym", "wel", "cy", "welsh"}, {"mya", "bur", "my", "burmese"}, {"khm", "khm", "km", "khmer"},
	{"lao", "lao", "lo", "lao"}, {"nep", "nep", "ne", "nepali"}, {"sin", "sin", "si", "sinhala"},
	{"bel", "bel", "be", "belarusian"}, {"yid", "yid", "yi", "yiddish"}, {"kur", "kur", "ku", "kurdish"},
}

// other codes and names of the languages above: Radarr/Sonarr name a few differently from the files.
var also = map[string]string{"nob": "nor", "nno": "nor", "nb": "nor", "nn": "nor", "cmn": "zho", "yue": "zho", "mandarin": "zho", "cantonese": "zho",
	"flemish": "nld", "farsi": "fas", "filipino": "tgl", "fil": "tgl", "castilian": "spa", "brazilian": "por", "pob": "por"}

var byKey = map[string]string{}
var nameOf = map[string]string{}
var shortOf = map[string]string{}

func init() {
	for _, e := range table {
		for _, k := range []string{e.t, e.b, e.a, e.name} {
			byKey[k] = e.t
		}
		nameOf[e.t], shortOf[e.t] = e.name, e.a
	}
	for k, t := range also {
		byKey[k] = t
	}
}

// Norm returns an ISO 639-2/T code, or "und" when the value is unknown or empty.
func Norm(value string) string {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return "und"
	}
	v = strings.TrimSpace(strings.SplitN(v, "(", 2)[0]) // "Portuguese (Brazil)"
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

// Short is the two-letter code ("fra" -> "fr"), or the value itself when there is none.
func Short(code string) string {
	if s, ok := shortOf[Norm(code)]; ok {
		return s
	}
	return code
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
