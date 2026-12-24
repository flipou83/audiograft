package clients

import (
	"regexp"
	"strings"
)

var normRx = regexp.MustCompile(`[^a-z0-9]+`)

// Norm reduces a name to lowercase letters and digits separated by single spaces, to compare release names.
func Norm(s string) string {
	return strings.TrimSpace(normRx.ReplaceAllString(strings.ToLower(s), " "))
}

// Ratio is Python's difflib.SequenceMatcher(None, a, b).ratio() (without the "autojunk" shortcut, which only matters
// for strings of 200 characters or more).
func Ratio(a, b string) float64 {
	x, y := []rune(a), []rune(b)
	if len(x)+len(y) == 0 {
		return 1
	}
	b2j := map[rune][]int{}
	for j, c := range y {
		b2j[c] = append(b2j[c], j)
	}
	m := matching(x, y, b2j, 0, len(x), 0, len(y))
	return 2 * float64(m) / float64(len(x)+len(y))
}

func longest(a, b []rune, b2j map[rune][]int, alo, ahi, blo, bhi int) (int, int, int) {
	besti, bestj, bestsize := alo, blo, 0
	j2len := map[int]int{}
	for i := alo; i < ahi; i++ {
		n := map[int]int{}
		js := b2j[a[i]]
		for _, j := range js {
			if j < blo {
				continue
			}
			if j >= bhi {
				break
			}
			k := j2len[j-1] + 1
			n[j] = k
			if k > bestsize {
				besti, bestj, bestsize = i-k+1, j-k+1, k
			}
		}
		j2len = n
	}
	return besti, bestj, bestsize
}

func matching(a, b []rune, b2j map[rune][]int, alo, ahi, blo, bhi int) int {
	i, j, k := longest(a, b, b2j, alo, ahi, blo, bhi)
	if k == 0 {
		return 0
	}
	total := k
	if alo < i && blo < j {
		total += matching(a, b, b2j, alo, i, blo, j)
	}
	if i+k < ahi && j+k < bhi {
		total += matching(a, b, b2j, i+k, ahi, j+k, bhi)
	}
	return total
}

var digitsRx = regexp.MustCompile(`\bs\d+ ?e\d+\b|\be\d+\b`) // season and episode

// SameName tells whether a download client's item name is the release title we asked Prowlarr for. Two names that differ
// by their episode are never the same: S01E01 and S01E02 look almost alike.
func SameName(a, b string) bool {
	x, y := Norm(a), Norm(b)
	if x == "" || y == "" {
		return false
	}
	if x == y {
		return true
	}
	a1, b1 := strings.Join(digitsRx.FindAllString(x, -1), " "), strings.Join(digitsRx.FindAllString(y, -1), " ")
	return Ratio(x, y) >= 0.93 && (a1 == b1 || a1 == "" || b1 == "")
}
