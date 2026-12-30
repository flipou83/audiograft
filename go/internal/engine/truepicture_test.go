//go:build cgo

package engine

import (
	"strings"
	"testing"

	"github.com/flipou83/audiograft/internal/media"
)

func TestTheTrialOfTheTruePicture(t *testing.T) {
	c, _ := newTestCtx(t)
	if c.TruePictureText() != "" || c.lookAtNextPicture() {
		t.Fatal("nothing yet")
	}
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "title": "Film (2001)", "path": "/m/a.mkv", "size": 5, "current": `{"video":{"res":"2160p","codec":"hevc","hdr":"hdr10","kbps":20000}}`})
	if !c.lookAtNextPicture() || c.lookAtNextPicture() {
		t.Fatal("measured once, even when the file cannot be read")
	}
	c.DB.KVSet(pictureKey+"radarr-1", pictureSeen{Path: "/m/a.mkv", Size: 5, Told: &media.TruePicture{Drop: .97, Frames: 24, Peak: 210, Average: 40}})
	if s := c.TruePictureText(); !strings.Contains(s, "1 of 1 films measured") || !strings.Contains(s, "ENLARGED? DARK HDR?") {
		t.Fatal(s)
	}
	c.DB.UpdateItem("radarr-1", F{"size": 6})
	if !c.lookAtNextPicture() {
		t.Fatal("another file: measured again")
	}
}
