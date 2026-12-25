//go:build cgo

package engine

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/flipou83/audiograft/internal/config"
)

func TestTheIndexersAreLookedAfter(t *testing.T) {
	c, _ := newTestCtx(t)
	idx := func(id int, name, base, privacy string, urls ...any) map[string]any {
		return map[string]any{"id": id, "name": name, "definitionName": name, "enable": true, "privacy": privacy, "protocol": "torrent", "language": "en-US", "tags": []any{}, "priority": 25, "appProfileId": 1,
			"indexerUrls": urls, "fields": []any{map[string]any{"name": "baseUrl", "value": base}, map[string]any{"name": "sort", "value": 3}},
			"capabilities": map[string]any{"categories": []any{map[string]any{"id": 2000}}}}
	}
	list := []map[string]any{idx(1, "Fine", "https://fine.org", "public"), idx(2, "Moved", "https://old.org", "public", "https://old.org", "https://new.org"), idx(3, "Guarded", "https://guard.org", "public"),
		idx(4, "Dead", "https://dead.org", "public", "https://dead.org", "https://dead2.org"), idx(5, "Account", "https://acc.org", "private"), idx(6, "Stale", "https://stale.org", "public")}
	schema := []map[string]any{idx(0, "Stale", "https://stale-new.org", "public"), idx(0, "Offer", "https://offer.org", "public"), idx(0, "Silent", "https://silent.org", "public"), idx(0, "Club", "https://club.org", "private"), idx(0, "Fine", "https://fine.org", "public")}
	ok := map[string]bool{"https://fine.org": true, "https://new.org": true, "https://stale-new.org": true, "https://offer.org": true}
	var log []string
	allDown := false
	now := time.Now().UTC()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
		switch {
		case p == "indexer" && r.Method == "GET":
			send(list)
		case p == "indexerstatus":
			var l []any
			for _, x := range list {
				if n := x["name"]; n != "Fine" || allDown {
					l = append(l, map[string]any{"indexerId": x["id"], "disabledTill": now.Add(time.Hour).Format(time.RFC3339), "mostRecentFailure": now.Format(time.RFC3339)})
				}
			}
			send(l)
		case p == "health":
			for _, x := range list {
				if x["name"] == "Stale" && fieldOf(x, "baseUrl")["value"] == "https://stale.org" {
					send([]any{map[string]any{"source": "OutdatedDefinitionCheck", "message": "Indexers are obsolete or have been updated: Stale"}})
					return
				}
			}
			send([]any{})
		case p == "indexerproxy":
			send([]any{map[string]any{"implementation": "FlareSolverr", "tags": []any{7}}})
		case p == "appprofile":
			send([]any{map[string]any{"id": 9, "enableRss": false}, map[string]any{"id": 4, "enableRss": true, "enableAutomaticSearch": true, "enableInteractiveSearch": true}})
		case p == "indexer/schema":
			send(schema)
		case p == "indexer/test":
			u := fmt.Sprint(fieldOf(m, "baseUrl")["value"])
			switch {
			case allDown:
			case u == "https://guard.org":
				if strings.Contains(string(b), `"tags":[7]`) {
					return
				}
				w.WriteHeader(400)
				send([]any{map[string]any{"errorMessage": "Unable to access guard, blocked by CloudFlare Protection."}})
				return
			case ok[u]:
				return
			}
			w.WriteHeader(400)
			send([]any{map[string]any{"errorMessage": "Unable to connect to indexer"}})
		case p == "indexer" && r.Method == "POST":
			m["id"] = float64(50 + len(log))
			list = append(list, m)
			log = append(log, fmt.Sprint("add ", m["name"], " ", fieldOf(m, "baseUrl")["value"], " profile ", m["appProfileId"]))
			send(m)
		default:
			for i, x := range list {
				if fmt.Sprint(x["id"]) == strings.TrimPrefix(p, "indexer/") {
					if r.Method == "DELETE" {
						log = append(log, fmt.Sprint("delete ", x["name"]))
						list = append(list[:i:i], list[i+1:]...)
					} else {
						log = append(log, fmt.Sprint("save ", m["name"], " ", fieldOf(m, "baseUrl")["value"], " ", m["tags"]))
						list[i] = m
					}
					break
				}
			}
			send(map[string]any{})
		}
	}))
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k"}})
	w := NewWorker(c, Hooks{})
	s := c.IndexerCareState()
	if err := w.indexerRound(&s); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(log, " | "); got != "add Stale (new) https://stale-new.org profile 1 | delete Stale | save Stale https://stale-new.org [] | save Moved https://new.org [] | save Guarded https://guard.org [7]" {
		t.Fatal(got)
	}
	if s.Repaired != 3 || len(s.Failing) != 2 || !s.Failing["Account"].Own || len(s.Offers) != 1 || s.Offers[0].Name != "Offer" {
		t.Fatalf("%+v", s)
	}
	log, allDown = nil, true
	for range 20 {
		_ = w.indexerRound(&s)
	}
	if len(log) != 0 || s.Failing["Dead"].Days != 1 {
		t.Fatal("none answers: it is not their fault", log, s.Failing["Dead"])
	}
	allDown = false
	for range 20 {
		_ = w.indexerRound(&s)
	}
	if got := strings.Join(log, " | "); got != "delete Dead" || s.Deleted != 1 || s.Failing["Account"] == nil {
		t.Fatal("two weeks without an answer; never the one with an account:", got)
	}
	c.DB.KVSet(careIdxKey, s)
	log = nil
	if err := c.AddIndexer("Offer"); err != nil || strings.Join(log, "") != "add Offer https://offer.org profile 4" || len(c.IndexerCareState().Offers) != 0 {
		t.Fatal(err, log)
	}
	if c.AddIndexer("Club") == nil {
		t.Fatal("only what is proposed")
	}
}
