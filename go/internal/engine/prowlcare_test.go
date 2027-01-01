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
				tags, _ := x["tags"].([]any)
				if base, _ := fieldOf(x, "baseUrl")["value"].(string); allDown || !ok[base] && len(tags) == 0 {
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
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "add": false}})
	day := careDay
	careDay = 0 // each round is a day
	t.Cleanup(func() { careDay = day })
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
	if got := strings.Join(log, " | "); got != "save Dead https://dead.org [] | save Account https://acc.org [] | delete Dead" || s.Deleted != 1 || s.Failing["Account"] == nil {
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

// fakeProwlarr is a Prowlarr with its list, its health and the addresses that answer.
type fakeProwlarr struct {
	list, schema []map[string]any
	ok           map[string]bool // addresses whose test passes
	aside        map[string]bool // put aside by Prowlarr
	health       []any
	log          []string
	next         int
}

func (f *fakeProwlarr) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	send := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	var m map[string]any
	_ = json.NewDecoder(r.Body).Decode(&m)
	p := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	now := time.Now().UTC()
	switch {
	case p == "indexer" && r.Method == "GET":
		send(f.list)
	case p == "indexerstatus":
		l := []any{}
		for _, x := range f.list {
			if f.aside[jstr(x, "name")] {
				l = append(l, map[string]any{"indexerId": x["id"], "disabledTill": now.Add(time.Hour).Format(time.RFC3339), "mostRecentFailure": now.Format(time.RFC3339)})
			}
		}
		send(l)
	case p == "health":
		send(f.health)
	case p == "indexer/schema":
		send(f.schema)
	case p == "indexer/test":
		if b, _ := fieldOf(m, "baseUrl")["value"].(string); !f.ok[b] {
			w.WriteHeader(400)
			send([]any{map[string]any{"errorMessage": "Unable to connect to indexer"}})
		}
	case p == "indexer" && r.Method == "POST":
		f.next++
		m["id"] = float64(100 + f.next)
		f.list = append(f.list, m)
		f.log = append(f.log, "add "+jstr(m, "name"))
		send(m)
	case strings.HasPrefix(p, "indexer/"):
		for i, x := range f.list {
			if fmt.Sprint(x["id"]) != strings.TrimPrefix(p, "indexer/") {
				continue
			}
			if r.Method == "DELETE" {
				f.log = append(f.log, "delete "+jstr(x, "name"))
				f.list = append(f.list[:i:i], f.list[i+1:]...)
			} else {
				f.log = append(f.log, fmt.Sprint("save ", jstr(m, "name"), " on=", m["enable"]))
				f.list[i] = m
			}
			break
		}
		send(map[string]any{})
	default:
		send([]any{})
	}
}

func (f *fakeProwlarr) took() string {
	s := strings.Join(f.log, " | ")
	f.log = nil
	return s
}

// The critical message of Prowlarr ("have no definition and will not work") stayed there for ever, one that fails was only
// written down for two weeks, and those that answer were only proposed.
func TestTheWarningsOfProwlarrGoAway(t *testing.T) {
	c, _ := newTestCtx(t)
	id := 0
	idx := func(name, base, privacy string) map[string]any {
		id++
		return map[string]any{"id": float64(id), "name": name, "definitionName": name, "enable": true, "privacy": privacy, "protocol": "torrent", "language": "en-US", "tags": []any{},
			"fields":       []any{map[string]any{"name": "baseUrl", "value": base}},
			"capabilities": map[string]any{"categories": []any{map[string]any{"id": 2000}}}}
	}
	club := idx("Club", "https://club.org", "private")
	club["fields"] = append(club["fields"].([]any), map[string]any{"name": "apikey", "value": "********"})
	mine := idx("Mine", "https://mine.org", "public")
	mine["enable"] = false // switched off by the person
	lost := idx("Lost", "", "public")
	lost["fields"] = []any{}
	f := &fakeProwlarr{ok: map[string]bool{}, aside: map[string]bool{"Sick": true, "Club": true, "Shy": true},
		list:   []map[string]any{idx("A", "https://a.org", "public"), idx("B", "https://b.org", "public"), idx("C", "https://c.org", "public"), idx("D", "https://d.org", "public"), idx("Shy", "https://shy.org", "public"), idx("Sick", "https://sick.org", "public"), club, mine, lost},
		schema: []map[string]any{idx("New", "https://new.org", "public"), idx("Mute", "https://mute.org", "public"), idx("XXX Films", "https://a.org", "public"), idx("A", "https://a.org", "public")},
		health: []any{map[string]any{"source": "IndexerNoDefinitionCheck", "type": "error", "message": "Indexers have no definition and will not work: Lost. Please remove and (or) re-add to Prowlarr."}}}
	for _, u := range []string{"a", "b", "c", "d", "shy", "new"} {
		f.ok["https://"+u+".org"] = true
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "offers": true, "add": true, "delete_dead": true}})
	day := careDay
	careDay = 0
	t.Cleanup(func() { careDay = day })
	w := NewWorker(c, Hooks{})
	s := c.IndexerCareState()
	round := func() string {
		if err := w.indexerRound(&s); err != nil {
			t.Fatal(err)
		}
		return f.took()
	}
	if got := round(); got != "add New" || s.Added != 1 {
		t.Fatal("the one that answers is added:", got)
	}
	if got := round(); got != "save Sick on=false | save Club on=false | delete Lost" {
		t.Fatal("second day:", got)
	}
	f.health, f.aside["Sick"], f.aside["Club"] = nil, false, false
	round()
	round()
	round()
	if got := fmt.Sprint(s.Failing["Shy"] != nil, s.Failing["Shy"].Off); got != "true true" {
		t.Fatal("five days of searches that fail: it rests", got)
	}
	f.ok["https://club.org"] = true // its site is back
	if got := round(); got != "save Club on=true" || s.Failing["Club"] != nil {
		t.Fatal("switched on again:", got)
	}
	for range 11 {
		round()
	}
	if s.Failing["Sick"] != nil || s.Deleted != 2 {
		t.Fatalf("after two weeks the public one is deleted: %d %+v", s.Deleted, s.Failing["Sick"])
	}
	for _, x := range f.list {
		if x["name"] == "Mine" && x["enable"] != false {
			t.Fatal("what the person switched off stays off")
		}
	}
	// the person switches one on again: it gets its chance
	for _, x := range f.list {
		if x["name"] == "Shy" {
			x["enable"] = true
		}
	}
	f.aside["Shy"] = false
	if round(); s.Failing["Shy"] != nil {
		t.Fatal("it works: forgotten")
	}
	// one look per day at the others, however often the round comes
	careDay = day
	n := len(s.Tested)
	s.Tested = map[string]float64{}
	if round(); len(s.Tested) != 0 || n == 0 {
		t.Fatal("tried too often")
	}
	if txt := c.IndexerCareText(); !strings.Contains(txt, "nothing done yet") {
		t.Fatal(txt)
	}
}

// The definitions could not be fetched: Prowlarr says that every indexer has none. Nothing is deleted.
func TestNoDefinitionAtAllIsNotTheirFault(t *testing.T) {
	c, _ := newTestCtx(t)
	f := &fakeProwlarr{ok: map[string]bool{"https://a.org": true}, health: []any{map[string]any{"source": "IndexerNoDefinitionCheck", "message": "Indexers have no definition and will not work: B, C, D. Please remove"}}}
	for i, n := range []string{"A", "B", "C", "D"} {
		f.list = append(f.list, map[string]any{"id": float64(i + 1), "name": n, "definitionName": n, "enable": true, "privacy": "public", "fields": []any{map[string]any{"name": "baseUrl", "value": "https://" + strings.ToLower(n) + ".org"}}})
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	_ = c.Cfg.Update(config.Map{"prowlarr": config.Map{"enabled": true, "url": srv.URL, "api_key": "k", "delete_dead": true}})
	day := careDay
	careDay = 0
	t.Cleanup(func() { careDay = day })
	w := NewWorker(c, Hooks{})
	s := c.IndexerCareState()
	for range 20 {
		_ = w.indexerRound(&s)
	}
	if got := f.took(); got != "" {
		t.Fatal(got)
	}
}
