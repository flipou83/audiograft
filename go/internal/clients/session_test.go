package clients

import (
	"net/http"
	"net/http/httptest"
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
