package media

import "testing"

// A line of the progress stuck after the name of a part of ffmpeg is not a damaged place: a new film was refused for
// "3 damaged places: [null @ 0x...] bitrate=N/A" while its video was identical to its source.
func TestProgressGluedToAMessageName(t *testing.T) {
	p := pass{}
	for _, l := range []string{
		"out_time_us=60000000",
		"[null @ 0x36dace40] bitrate=N/A",
		"Application provided invalid, non monotonically increasing dts to muxer in stream 1: 5 >= 5",
		"[null @ 0xd327440] [error] frame=120",
		"out_time_us=120000000",
		"[aist#0:1/dts @ 0x55d0] [dec:dca @ 0x55d1] out_time_us=180000000",
	} {
		p.read(l)
	}
	if len(p.times) != 0 || p.sample != "" {
		t.Fatalf("counted as damage: %v %q", p.times, p.sample)
	}
	if p.frames != 120 || p.end != 180 {
		t.Fatalf("the progress was lost: frames %v, end %v", p.frames, p.end)
	}
	p.read("[hevc @ 0x1] Could not find ref with POC 5")
	p.read("Invalid NAL unit size (12 > 4).")
	if len(p.times) != 2 {
		t.Fatalf("real errors must still count: %v", p.times)
	}
}
