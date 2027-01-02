package web

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

// The door. Without a password the page is open to the whole home network. With one, the page shows a login form (made
// so that a password manager fills it), and the browser then keeps a signed cookie. Only a fingerprint of the password is
// written in the settings. Programs may still use the older way (HTTP Basic).

const (
	cookieName  = "audiograft_session"
	sessionDays = 90
	hashRounds  = 200_000
	hashPrefix  = "pbkdf2$"
)

// HashPassword is what is kept of a password.
func HashPassword(pw string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	k, _ := pbkdf2.Key(sha256.New, pw, salt, hashRounds, 32)
	e := base64.RawStdEncoding
	return fmt.Sprintf("%s%d$%s$%s", hashPrefix, hashRounds, e.EncodeToString(salt), e.EncodeToString(k))
}

func passwordOK(kept, typed string) bool {
	if !strings.HasPrefix(kept, hashPrefix) { // written by an older version, as it was typed
		return kept != "" && subtle.ConstantTimeCompare([]byte(kept), []byte(typed)) == 1
	}
	p := strings.Split(kept, "$")
	if len(p) != 4 {
		return false
	}
	n, _ := strconv.Atoi(p[1])
	salt, e1 := base64.RawStdEncoding.DecodeString(p[2])
	want, e2 := base64.RawStdEncoding.DecodeString(p[3])
	if n < 1 || n > 10_000_000 || e1 != nil || e2 != nil {
		return false
	}
	k, err := pbkdf2.Key(sha256.New, typed, salt, n, len(want))
	return err == nil && subtle.ConstantTimeCompare(k, want) == 1
}

// door holds the key that signs the sessions and the count of wrong passwords.
type door struct {
	mu    sync.Mutex
	key   []byte
	wrong map[string]*tries
	one   sync.Mutex // one password checked at a time: tries sent together cannot all pass the limit
	good  sync.Map   // the last Basic password that was right (checking a fingerprint takes a tenth of a second)
}

type tries struct {
	n     int
	until time.Time
}

func (d *door) signKey() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.key != nil {
		return d.key
	}
	p := filepath.Join(ConfigDir, "session.key")
	if b, err := os.ReadFile(p); err == nil && len(b) == 32 {
		d.key = b
		return b
	}
	d.key = make([]byte, 32)
	_, _ = rand.Read(d.key)
	if ConfigDir != "" {
		_ = os.WriteFile(p, d.key, 0o600)
	}
	return d.key
}

func (d *door) sign(text, secret string) string {
	h := hmac.New(sha256.New, d.signKey())
	h.Write([]byte(text + "\x00" + secret)) // changing the password ends every session
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (d *door) token(secret string) string {
	r := make([]byte, 9)
	_, _ = rand.Read(r)
	text := fmt.Sprintf("%d.%s", time.Now().Add(sessionDays*24*time.Hour).Unix(), base64.RawURLEncoding.EncodeToString(r))
	return text + "." + d.sign(text, secret)
}

func (d *door) tokenOK(tok, secret string) bool {
	i := strings.LastIndexByte(tok, '.')
	if i < 0 || !hmac.Equal([]byte(tok[i+1:]), []byte(d.sign(tok[:i], secret))) {
		return false
	}
	exp, _ := strconv.ParseInt(strings.SplitN(tok, ".", 2)[0], 10, 64)
	return time.Now().Unix() < exp
}

// waitFor is how long this address must wait before another try (0 = none).
func (d *door) waitFor(who string) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t := d.wrong[who]; t != nil {
		return time.Until(t.until)
	}
	return 0
}

func (d *door) result(who string, ok bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ok {
		delete(d.wrong, who)
		return
	}
	if d.wrong == nil || len(d.wrong) > 1000 {
		d.wrong = map[string]*tries{}
	}
	t := d.wrong[who]
	if t == nil {
		t = &tries{}
		d.wrong[who] = t
	}
	if t.n++; t.n >= 5 { // five free tries, then 30 s, 1 min, 2 min... up to 15 min
		t.until = time.Now().Add(min(15*time.Minute, 30*time.Second<<min(t.n-5, 5)))
	}
}

func addrOf(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

func (s *Server) credentials() (user, pw string, on bool) {
	c := s.Cfg.Get()
	user, pw = strings.TrimSpace(config.Str(c, "auth.username")), config.Str(c, "auth.password")
	return user, pw, user != "" || pw != ""
}

func (s *Server) loginOK(user, typed string) bool {
	u, p, _ := s.credentials()
	okU := u == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(u)), []byte(strings.ToLower(strings.TrimSpace(user)))) == 1
	okP := passwordOK(p, typed) || (p == "" && typed == "")
	return okU && okP
}

func (s *Server) inside(r *http.Request) bool {
	u, p, on := s.credentials()
	if !on {
		return true
	}
	if c, err := r.Cookie(cookieName); err == nil && s.door.tokenOK(c.Value, u+"\x00"+p) {
		return true
	}
	gu, gp, ok := r.BasicAuth()
	if !ok {
		return false
	}
	sum := sha256.Sum256([]byte(gu + "\x00" + gp + "\x00" + p))
	if _, seen := s.door.good.Load(sum); seen {
		return true
	}
	who := addrOf(r)
	s.door.one.Lock()
	defer s.door.one.Unlock()
	if s.door.waitFor(who) > 0 {
		return false
	}
	good := s.loginOK(gu, gp)
	s.door.result(who, good)
	if good {
		s.door.good.Clear()
		s.door.good.Store(sum, true)
	}
	return good
}

func (s *Server) openSession(w http.ResponseWriter, r *http.Request) {
	u, p, on := s.credentials()
	if !on {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.door.token(u + "\x00" + p), Path: "/", MaxAge: sessionDays * 86400, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"})
}

// auth lets the page itself through (it holds nothing private and shows the login form), and nothing else.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.HasPrefix(r.URL.Path, "/api/"), r.URL.Path == "/api/health", r.URL.Path == "/api/login", r.URL.Path == "/api/session", strings.HasPrefix(r.URL.Path, "/api/hook/"), strings.HasPrefix(r.URL.Path, "/api/list/"), strings.HasPrefix(r.URL.Path, "/api/node/"): // (the last ones ask for a secret of their own)
		case !s.inside(r):
			writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "login": true, "message": "Authentication required"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) loginRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/session", func(w http.ResponseWriter, r *http.Request) {
		u, _, on := s.credentials()
		writeJSON(w, 200, map[string]any{"needed": on, "inside": s.inside(r), "user": u != ""})
	})
	mux.HandleFunc("POST /api/login", func(w http.ResponseWriter, r *http.Request) {
		who := addrOf(r)
		var b struct{ Username, Password string }
		_ = json.NewDecoder(r.Body).Decode(&b) // read before the lock: a slow sender must not hold the others
		s.door.one.Lock()
		defer s.door.one.Unlock()
		if d := s.door.waitFor(who); d > 0 {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "message": fmt.Sprintf("Too many wrong passwords: try again in %d s", int(d.Seconds())+1)})
			return
		}
		ok := s.loginOK(b.Username, b.Password)
		s.door.result(who, ok)
		if !ok {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "message": "Wrong user name or password"})
			return
		}
		s.openSession(w, r)
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("POST /api/logout", func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		writeJSON(w, 200, map[string]any{"ok": true})
	})
}

// securePassword turns a password typed on the page into its fingerprint, and refuses half a login.
func (s *Server) securePassword(body config.Map) error {
	a, ok := body["auth"].(config.Map)
	if !ok {
		return nil
	}
	oldU, oldP, _ := s.credentials()
	u, p := oldU, oldP
	if v, ok := a["username"].(string); ok {
		u = strings.TrimSpace(v)
	}
	if v, ok := a["password"].(string); ok && v != config.Mask {
		if p = v; v != "" {
			if len([]rune(v)) < 8 {
				return fmt.Errorf("the password is too short: 8 characters at least")
			}
			p = HashPassword(v)
			a["password"] = p
		}
	}
	if u != "" && p == "" {
		return fmt.Errorf("a user name without a password protects nothing: type a password too")
	}
	return nil
}

// ResetPassword opens the page again: for someone who has lost the password and can restart the container with
// AUDIOGRAFT_RESET_PASSWORD=1.
func (s *Server) ResetPassword() {
	if os.Getenv("AUDIOGRAFT_RESET_PASSWORD") != "" {
		_ = s.Cfg.Update(config.Map{"auth": config.Map{"username": "", "password": ""}})
		log.Print("the password was removed because AUDIOGRAFT_RESET_PASSWORD is set: remove that setting, then choose a new password")
	}
	if _, p, _ := s.credentials(); p != "" && !strings.HasPrefix(p, hashPrefix) {
		_ = s.Cfg.Update(config.Map{"auth": config.Map{"password": HashPassword(p)}})
	}
}
