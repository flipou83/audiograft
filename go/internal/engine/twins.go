package engine

import (
	"math"
	"regexp"

	"github.com/flipou83/audiograft/internal/planner"
	"github.com/flipou83/audiograft/internal/releases"
)

// One release is often announced several times (several indexers, several posts): the same name and about the same size
// are the same files. Once one of them has been downloaded and measured, the others are never downloaded to be measured
// again: they are known already. A copy that could not be measured teaches nothing, so another one is still tried.

// sameFiles: indexers announce slightly different sizes for the same files: same name and size within 15 %.
func sameFiles(titleA string, sizeA float64, titleB string, sizeB float64) bool {
	margin := 0.15
	if reNoGroup.MatchString(titleA) { // a name made up by the indexer says nothing about the files: only the size can
		margin = 0.01
	}
	return sameRelease(planner.PlainTitle(titleA), planner.PlainTitle(titleB)) && (sizeA == 0 || sizeB == 0 || math.Abs(sizeA-sizeB) <= margin*math.Max(sizeA, sizeB))
}

// reNoGroup: "Earth (2007) DVDRip XVID NoGroup", three different posts under the same name on 24 December 2026.
var reNoGroup = regexp.MustCompile(`(?i)[ ._-]no[ ._-]?group\s*$`)

// oldCopy: a DVD copy of the XviD years whose name says nothing of its sound. What the custom formats of Radarr/Sonarr make
// of such a name is no announcement: it is only used once it was read.
func oldCopy(title string) bool {
	return reXviD.MatchString(title) && len(releases.ParseTitle(title, nil, "", nil).Audio) == 0
}

var reXviD = regexp.MustCompile(`(?i)\b(?:xvid|divx)\b`)

type twinRow struct {
	title  string
	size   float64
	probed int // as in the database: 2 = not to be measured again
	view   releases.View
}

// measured: the whole version was downloaded and read (not only tried, not only its header).
func (r twinRow) measured() bool { return r.probed >= 2 && r.view.Probed >= 2 }

// shareMeasurements gives what was measured in one copy to the copies not measured yet (never the kept file itself).
// It returns the rows that learned something.
func shareMeasurements(rows []twinRow) []int {
	var changed []int
	for i := range rows {
		if rows[i].probed >= 2 {
			continue
		}
		for _, m := range rows {
			if m.measured() && sameFiles(m.title, m.size, rows[i].title, rows[i].size) {
				v := m.view
				v.Cache = nil
				rows[i].view, rows[i].probed = v, 2
				changed = append(changed, i)
				break
			}
		}
	}
	return changed
}

// onePerMeasuredRelease says which rows stay in the choice: of the copies of a measured release only one, the one whose
// file is still here if any, so that the plan never downloads a twin of what it already has.
func onePerMeasuredRelease(rows []twinRow) []bool {
	stays := make([]bool, len(rows))
	for i := range stays {
		stays[i] = true
	}
	rank := func(r twinRow) int {
		switch {
		case r.measured() && r.view.Cache != nil:
			return 2
		case r.measured():
			return 1
		}
		return 0
	}
	for i := range rows {
		if !stays[i] || !rows[i].measured() {
			continue
		}
		group := []int{}
		best := i
		for j := range rows {
			if stays[j] && sameFiles(rows[i].title, rows[i].size, rows[j].title, rows[j].size) {
				group = append(group, j)
				if rank(rows[j]) > rank(rows[best]) {
					best = j
				}
			}
		}
		for _, j := range group {
			stays[j] = j == best
		}
	}
	return stays
}
