//go:build cgo

package sqlite

/*
#include <sqlite3.h>
#include <stdlib.h>

// fold writes a text in small letters without accents (never longer than the text).
static int fold(const unsigned char *s, int n, char *o) {
	static const char latin[] = "aaaaaaaceeeeiiiidnoooooxouuuuyts"; // U+00C0 to U+00DF, then the same letters in small
	int i = 0, k = 0;
	while (i < n) {
		unsigned char c = s[i], d = i + 1 < n ? s[i + 1] : 0;
		if (c == 0xC3 && d >= 0x80 && d < 0xC0) {
			o[k++] = latin[(d - 0x80) & 31];
			if (((d - 0x80) & 31) == 6) o[k++] = 'e'; // æ
			i += 2;
		} else if (c == 0xC5 && (d == 0x92 || d == 0x93)) { // œ
			o[k++] = 'o'; o[k++] = 'e'; i += 2;
		} else if (c == 0xC5 && d == 0xB8) { // Ÿ
			o[k++] = 'y'; i += 2;
		} else if (c == 0xE2 && d == 0x80 && i + 2 < n && (s[i + 2] == 0x98 || s[i + 2] == 0x99)) { // the curly apostrophe of a phone
			o[k++] = '\''; i += 3;
		} else {
			o[k++] = c >= 'A' && c <= 'Z' ? c + 32 : c; i++;
		}
	}
	return k;
}

static void plain(sqlite3_context *x, int n, sqlite3_value **v) {
	const unsigned char *s = sqlite3_value_text(v[0]);
	if (!s) return;
	int len = sqlite3_value_bytes(v[0]);
	char *o = sqlite3_malloc(len + 1);
	if (!o) { sqlite3_result_error_nomem(x); return; }
	sqlite3_result_text(x, o, fold(s, len, o), sqlite3_free);
}

static int add_plain(sqlite3 *h) { return sqlite3_create_function(h, "plain", 1, SQLITE_UTF8 | SQLITE_DETERMINISTIC, 0, plain, 0, 0); }
*/
import "C"

import (
	"strings"
	"unsafe"
)

// Like is the pattern (ESCAPE '\') that finds a text anywhere in plain(column): "etre" finds "Être", and the curly
// apostrophe of a phone finds the straight one. LIKE alone only knows the letters without accents: "Être", typed as it is
// written, found nothing.
func Like(text string) string {
	if text != "" {
		o := make([]byte, len(text))
		text = string(o[:C.fold((*C.uchar)(unsafe.StringData(text)), C.int(len(text)), (*C.char)(unsafe.Pointer(&o[0])))])
	}
	return "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(text) + "%"
}

func addPlain(h unsafe.Pointer) { C.add_plain((*C.sqlite3)(h)) }
