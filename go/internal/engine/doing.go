//go:build cgo

package engine

import "strings"

// What a file is really going through, in one word for the page: its step is a whole sentence, translated on the way.
var doings = []struct{ step, code string }{
	{"Assembling the new file", "join"},
	{"Replacing the file", "place"},
	{"Verifying the result", "look"},
	{"Verifying the video is bit-for-bit identical", "video"},
	{"Comparing the pictures at several places", "video"},
	{"Verifying the added audio is bit-for-bit identical", "audio"},
	{"Verifying sound alignment in the new file", "sync"},
	{"Checking that the sound lines up", "sync"},
	{"Checking that the dub is in step with the original", "sync"},
	{"Checking that the subtitles line up", "subs"},
	{"Checking that it is the same film", "same"},
	{"Listening to the language of a track", "listen"},
	{"Analysing the download", "look"},
	{"Keeping only the sound", "extract"},
	{"Cleaning the file", "clean"},
	{"Verifying the cleaned file", "look"},
	{"Check of the added sound", "sound"},
	{"Video check of the whole new film", "whole"},
	{"Quick video check: start and end", "ends"},
	{stepRoom, "room"},
	{stepWatched, "watched"},
}

// Doing is that word ("" = nothing more to say than the step).
func Doing(step string) string {
	for _, d := range doings {
		if strings.HasPrefix(step, d.step) {
			return d.code
		}
	}
	return ""
}
