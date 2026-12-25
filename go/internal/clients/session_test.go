package clients

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestOneLoginIsSharedAndARefusedPasswordIsNotHammered(t *testing.T) {
	var logins atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			logins.Add(1)
			if r.FormValue("password") == "good" {
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "1", Path: "/"})
				w.Write([]byte("Ok."))
			} else {
				w.Write([]byte("Fails."))
			}
			return
		}
		if _, err := r.Cookie("SID"); err != nil {
			w.WriteHeader(403)
			return
		}
		w.Write([]byte("v5.0"))
	}))
	defer srv.Close()
	ask := func(pw string) {
		var wg sync.WaitGroup
		for range 20 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, err := NewQBit(srv.URL, "me", pw).Version()
				if (err == nil) != (pw == "good") || (pw == "good" && v != "v5.0") {
					t.Error(pw, v, err)
				}
			}()
		}
		wg.Wait()
	}
	ask("good")
	if n := logins.Load(); n != 1 {
		t.Fatal("twenty questions must log in once, not", n)
	}
	ask("wrong")
	if n := logins.Load(); n != 2 {
		t.Fatal("a refused password is tried once, not", n-1)
	}
}

func TestBadAddressIsAnErrorNotACrash(t *testing.T) {
	for _, pw := range []string{"", "x"} {
		if _, err := NewQBit("192.168.1.5 :8080", "me", pw).Version(); err == nil {
			t.Fatal("expected an error")
		}
	}
}

// Since 5.2, qBittorrent answers 401 to a wrong password (it was 200 and "Fails."), 204 to a good one, and still 401 when
// it refuses the name it is called by. A wrong password must be sent once, not twice: five of them and it bans the address.
func TestANewQBittorrentRefusesThePassword(t *testing.T) {
	logins, badHost := 0, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_, err := r.Cookie("QBT_SID_8080")
		switch {
		case badHost:
			w.WriteHeader(401)
		case r.URL.Path == "/api/v2/auth/login":
			logins++
			if r.Form.Get("password") != "good" {
				w.WriteHeader(401)
				_, _ = w.Write([]byte("Unauthorized"))
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "QBT_SID_8080", Value: "x", Path: "/"})
			w.WriteHeader(204)
		case err != nil:
			w.WriteHeader(403)
			_, _ = w.Write([]byte("Forbidden"))
		default:
			_, _ = w.Write([]byte("v5.3.1"))
		}
	}))
	defer srv.Close()
	if v, err := NewQBit(srv.URL, "me", "good").Version(); err != nil || v != "v5.3.1" || logins != 1 {
		t.Fatalf("good password: %q %v, %d logins", v, err, logins)
	}
	logins = 0
	q := NewQBit(srv.URL, "me", "bad")
	for range 3 {
		if _, err := q.Version(); !errors.Is(err, ErrAway) || !strings.Contains(err.Error(), "refused the user name or password") {
			t.Fatal(err)
		}
	}
	if logins != 1 {
		t.Fatalf("the wrong password was sent %d times", logins)
	}
	badHost = true
	if _, err := NewQBit(srv.URL, "me", "other").Version(); !errors.Is(err, ErrAway) || !strings.Contains(err.Error(), "Host header validation") {
		t.Fatal(err)
	}
}

// qBittorrent may be set not to start what it is given, or to stop once the list of files has come. Ours must start.
func TestATorrentIsAddedStarted(t *testing.T) {
	var got url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		got = r.PostForm
	}))
	defer srv.Close()
	if err := NewQBit(srv.URL, "", "").Add("magnet:?xt=urn:btih:aa", "c", "t", ""); err != nil {
		t.Fatal(err)
	}
	if got.Get("paused") != "false" || got.Get("stopped") != "false" || got.Get("stopCondition") != "None" {
		t.Fatal(got)
	}
}
