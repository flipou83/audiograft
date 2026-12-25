package web

import (
	"fmt"
	"html"
	"log"
	"net/http"
	"time"

	"github.com/flipou83/audiograft/internal/selfupdate"
)

func updateInTrouble() {
	v := newBuild()
	if v == "" {
		return
	}
	if _, err := selfupdate.Install(ConfigDir, BuiltIn); err != nil {
		log.Printf("version %s could not be installed: %v", v, err)
		return
	}
	selfupdate.SetAutoTried(ConfigDir, v)
	log.Printf("version %s is installed: starting", v)
	selfupdate.Restart(0)
	time.Sleep(time.Minute)
}

// ShowTrouble keeps the program up when its database cannot be opened (a full disk, a damaged file): the page says why,
// and the program starts for good as soon as the database opens. Before, it stopped at once, Docker started it again and
// again, and after three times the update itself was taken for the culprit and thrown away.
//
// The cause may also be the program itself (a version that does not know this database): a new version is then installed
// from here too (auto: the owner lets it update by itself), otherwise nothing could ever repair it from a distance.
func ShowTrouble(addr, configDir string, err error, auto bool, try func() error) {
	log.Printf("cannot open the database: %v", err)
	selfupdate.MarkHealthy(configDir) // the program is not at fault
	why := html.EscapeString(err.Error())
	go func() {
		for n := 1; ; n++ {
			time.Sleep(20 * time.Second)
			if try() == nil {
				log.Print("the database opens again: starting")
				selfupdate.Restart(0)
				time.Sleep(time.Minute)
			}
			if auto && n%90 == 9 { // after 3 minutes, then every half hour
				updateInTrouble()
			}
		}
	}()
	page := fmt.Sprintf(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Audiograft</title>
<body style="background:#000;color:#ddd;font:16px system-ui;max-width:40em;margin:3em auto;padding:0 1em"><h1 style="color:#f3a2a2">Audiograft ne peut pas ouvrir sa base de données</h1>
<p>Cause : <b>%s</b></p><p>Le plus souvent, le disque du dossier /config est plein. Libère de la place : Audiograft réessaie tout seul toutes les 20 secondes.</p>
<p>Si le fichier est abîmé, une copie se trouve dans /config/backups. Arrête Audiograft, renomme la copie en <b>audiograft-go.db</b> et supprime audiograft-go.db-wal et audiograft-go.db-shm.</p>
<hr><p>Audiograft cannot open its database (%s). It tries again every 20 seconds. The copies are in /config/backups.</p>`, why, why)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/health" { // up, so that Docker does not restart it in a loop
			writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(page))
	})
	log.Fatal((&http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
}
