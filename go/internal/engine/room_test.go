//go:build cgo

package engine

import (
	"testing"
	"time"
)

func TestRoomOfTheFilms(t *testing.T) {
	// two shares of one pool, and another drive
	r := addRooms([]RoomState{{FreeGB: 18400, TotalGB: 60000, Same: false}, {FreeGB: 18400.5, TotalGB: 30000, Same: false}, {FreeGB: 900, TotalGB: 4000, Same: true}})
	if r == nil || r.FreeGB != 19300 || r.TotalGB != 64000 || r.Same {
		t.Fatalf("%+v", r)
	}
	if r := addRooms([]RoomState{{FreeGB: 900, TotalGB: 4000, Same: true}}); !r.Same {
		t.Fatal("the drive of the downloads")
	}
	if addRooms(nil) != nil {
		t.Fatal("unknown")
	}
	c, _ := newTestCtx(t)
	c.DB.UpsertItem("radarr-1", F{"app": "radarr", "arr_id": 1, "title": "x", "size": int64(5 << 30), "path": t.TempDir() + "/x (2001)/x.mkv"})
	for end := time.Now().Add(5 * time.Second); c.LibraryRoom() == nil && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if r := c.LibraryRoom(); r == nil || r.TotalGB <= 0 || r.UsedGB != 5 {
		t.Fatalf("%+v", r)
	}
}
