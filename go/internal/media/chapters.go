package media

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Chapter is one mark of a film: where it starts, in seconds, and its title.
type Chapter struct {
	Start float64 `json:"s"`
	Title string  `json:"t,omitempty"`
}

// Chapters reads the marks of a file, or of the start of one.
func Chapters(path string) ([]Chapter, error) {
	out, se, err := run(2*time.Minute, "ffprobe", "-v", "error", "-of", "json", "-show_chapters", path)
	if err != nil {
		return nil, fmt.Errorf("ffprobe: %v %s", err, strings.TrimSpace(se))
	}
	return parseChapters([]byte(out))
}

func parseChapters(b []byte) ([]Chapter, error) {
	var j struct {
		Chapters []struct {
			Start string            `json:"start_time"`
			Tags  map[string]string `json:"tags"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	var l []Chapter
	for _, c := range j.Chapters {
		s, err := strconv.ParseFloat(c.Start, 64)
		if err != nil || (len(l) > 0 && s <= l[len(l)-1].Start) {
			continue
		}
		l = append(l, Chapter{Start: max(0, s), Title: strings.TrimSpace(c.Tags["title"])})
	}
	return l, nil
}

var (
	numbered = regexp.MustCompile(`(?i)^(chapter|chapitre|kapitel|cap[ií]tulo|capitolo|hoofdstuk|rozdzia[łl]|kapitola|глава|scene|sc[eè]ne|szene|part|partie|ch|chap|track|title|チャプター|第)?[\s._#:-]*(\d{1,3}|[ivxlc]{1,7})?\s*(章|話)?[\s.:-]*$`)
	aClock   = regexp.MustCompile(`^\(?\d{1,2}[:.]\d{2}([:.]\d{2})?([.,:]\d+)?\)?[\s:;-]*`)
	aNumber  = regexp.MustCompile(`(?i)^(chapter|chapitre|kapitel|cap[ií]tulo|capitolo|hoofdstuk|scene|sc[eè]ne)\s*\d{1,3}\s*[.:)–—-]+\s*`)
)

// ChapterTitle is the real title of a mark, without its number ("Chapter 3: The Escape" -> "The Escape"); "" when it says
// nothing ("Chapter 03", "00:12:40.000").
func ChapterTitle(s string) string {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(strings.ToValidUTF8(s, "")), `"`))
	s = strings.TrimSpace(aClock.ReplaceAllString(s, ""))
	if numbered.MatchString(s) {
		return ""
	}
	return strings.TrimSpace(aNumber.ReplaceAllString(s, ""))
}

// Titled says whether most marks have a real title.
func Titled(l []Chapter) bool {
	n, seen := 0, map[string]bool{}
	for _, c := range l {
		if t := strings.ToLower(ChapterTitle(c.Title)); t != "" && !seen[t] {
			n++
			seen[t] = true // (the name of the film on every mark is no title)
		}
	}
	return n >= 3 && float64(n) >= 0.6*float64(len(l))
}

// ChaptersXML writes the marks the way mkvmerge and mkvpropedit read them. lang: ISO 639-2/B, or "und".
func ChaptersXML(l []Chapter, lang string) []byte {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<Chapters>\n <EditionEntry>\n")
	for _, c := range l {
		ms := int64(c.Start*1000 + 0.5)
		fmt.Fprintf(&b, "  <ChapterAtom><ChapterTimeStart>%02d:%02d:%02d.%03d</ChapterTimeStart><ChapterDisplay><ChapterString>", ms/3600000, ms/60000%60, ms/1000%60, ms%1000)
		_ = xml.EscapeText(&b, []byte(c.Title))
		fmt.Fprintf(&b, "</ChapterString><ChapterLanguage>%s</ChapterLanguage></ChapterDisplay></ChapterAtom>\n", lang)
	}
	b.WriteString(" </EditionEntry>\n</Chapters>\n")
	return []byte(b.String())
}

// SetChapters writes the marks in a Matroska file, in place: only its table of chapters changes.
func SetChapters(path, xmlPath string) error {
	out, se, err := run(10*time.Minute, "mkvpropedit", path, "--chapters", xmlPath)
	if err != nil {
		return fmt.Errorf("mkvpropedit: %v %s", err, strings.TrimSpace(lastLine(out+"\n"+se)))
	}
	return nil
}

func lastLine(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return l[len(l)-1]
}

// MarkForced marks subtitles (by the number of their track) as the lines a dub does not translate.
func MarkForced(path string, numbers []int) error {
	args := []string{path}
	for _, n := range numbers {
		args = append(args, "--edit", fmt.Sprintf("track:@%d", n), "--set", "flag-forced=1")
	}
	out, se, err := run(10*time.Minute, "mkvpropedit", args...)
	if err != nil {
		return fmt.Errorf("mkvpropedit: %v %s", err, strings.TrimSpace(lastLine(out+"\n"+se)))
	}
	return nil
}

// Untitle takes out the title written in a film, and the name of its picture (often the site it came from).
func Untitle(path string) error {
	out, se, err := run(10*time.Minute, "mkvpropedit", path, "--edit", "info", "--delete", "title", "--edit", "track:v1", "--delete", "name")
	if err != nil {
		return fmt.Errorf("mkvpropedit: %v %s", err, strings.TrimSpace(lastLine(out+"\n"+se)))
	}
	return nil
}
