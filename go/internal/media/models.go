package media

import (
	"bufio"
	"bytes"
	_ "embed"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// The model of a graphics chip, from its PCI number, and what its maker says it reads. This is what is expected: the test
// films (chips.go) say what really works here. When the two differ, the driver is missing or too old.

//go:embed chips/models.txt
var modelList []byte

var models = sync.OnceValue(func() map[string]string {
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(modelList))
	for sc.Scan() {
		if l := sc.Text(); len(l) > 10 && l[0] != '#' {
			out[l[:9]] = l[10:]
		}
	}
	return out
})

var (
	old    = []string{"h264_8"}
	hevc8  = []string{"h264_8", "hevc_8"}
	hevc10 = []string{"h264_8", "hevc_8", "hevc_10"}
	av1    = []string{"h264_8", "hevc_8", "hevc_10", "av1_8", "av1_10"}
	deep   = append([]string{"h264_10"}, av1...) // H.264 in 10 bits too
)

// families: the first line that fits says what a chip reads. Intel goes by number, the others by the code name of the
// chip. What is in no line is not known: only the test counts.
var families = []struct {
	vendor string
	fits   *regexp.Regexp
	reads  []string
}{
	// Tiger Lake, DG1, Rocket Lake, Alder Lake, Raptor Lake, Arc, Meteor and Arrow Lake, Lunar Lake, Battlemage, Panther Lake
	{"8086", regexp.MustCompile(`^(9a|49|4c|46|a7|56|4f|7d|67|64|e2|b0|fd)`), av1},
	// Kaby, Amber, Coffee, Comet, Ice, Apollo, Gemini, Elkhart and Jasper Lake
	{"8086", regexp.MustCompile(`^(59|87c|3e|9b|8a|5a8|1a8|31|45|4e)`), hevc10},
	{"8086", regexp.MustCompile(`^(19|22b)`), hevc8}, // Skylake, Braswell
	{"8086", regexp.MustCompile(`^(16|0d|0a|04|01|0f)`), old},

	{"10de", regexp.MustCompile(`^GB20`), deep},                    // GeForce RTX 50
	{"10de", regexp.MustCompile(`^(AD1|GA10[2-7])`), av1},          // RTX 40, RTX 30
	{"10de", regexp.MustCompile(`^(TU1|GV100|GP10[0-7])`), hevc10}, // RTX 20, GTX 16, GTX 10
	{"10de", regexp.MustCompile(`^GM206`), hevc10},                 // GTX 950, 960
	{"10de", regexp.MustCompile(`^(GM20|GM107|GK)`), old},

	{"1002", regexp.MustCompile(`^Navi 24`), hevc10}, // Radeon RX 6400, 6500: no AV1, unlike the other RX 6000
	{"1002", regexp.MustCompile(`^(Navi [234]|Rembrandt|Phoenix|HawkPoint|Hawk Point|Raphael|Granite Ridge|Strix|Krackan|Mendocino|VanGogh|Van Gogh|Aerith|Sephiroth)`), av1},
	{"1002", regexp.MustCompile(`^(Navi 1|Vega|Raven|Picasso|Renoir|Lucienne|Cezanne|Barcelo|Ellesmere|Baffin|Lexa|Polaris)`), hevc10},
	{"1002", regexp.MustCompile(`^(Fiji|Carrizo|Wani)`), hevc8},
	{"1002", regexp.MustCompile(`^(Tonga|Hawaii|Bonaire|Pitcairn|Curacao|Tahiti|Cape Verde|Oland|Kaveri|Kabini|Mullins)`), old},
}

// expected is what the maker says of a chip (nil = not known).
func expected(vendor, device string) map[string]bool {
	name := models()[vendor+" "+device]
	for _, f := range families {
		if f.vendor != vendor || !f.fits.MatchString(map[bool]string{true: device, false: name}[vendor == "8086"]) {
			continue
		}
		out := map[string]bool{}
		for _, k := range f.reads {
			out[k] = true
		}
		return out
	}
	return nil
}

var pciDevices = "/sys/bus/pci/devices"

// chipID gives the PCI numbers of a chip.
func chipID(device string) (vendor, id string) {
	read := func(dir, what string) string {
		b, _ := os.ReadFile(filepath.Join(dir, what))
		return strings.TrimPrefix(strings.TrimSpace(string(b)), "0x")
	}
	if device != nvidia {
		dir := filepath.Join(drmClass, filepath.Base(device), "device")
		return read(dir, "vendor"), read(dir, "device")
	}
	l, _ := filepath.Glob(filepath.Join(pciDevices, "*"))
	for _, dir := range l { // a display card (class 03) made by NVIDIA
		if read(dir, "vendor") == "10de" && strings.HasPrefix(read(dir, "class"), "03") {
			return "10de", read(dir, "device")
		}
	}
	return "10de", ""
}

// modelName shortens "Kaby Lake-S GT2 [HD Graphics 630]" to what is written on the box.
func modelName(vendor, id string) string {
	n := models()[vendor+" "+id]
	if i, j := strings.IndexByte(n, '['), strings.LastIndexByte(n, ']'); i >= 0 && j > i {
		return n[i+1 : j]
	}
	return n
}
