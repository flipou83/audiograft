package clients

import (
	"encoding/json"
	"net/url"
)

// How each program is set. Everything here only reads.

// Settings are the settings of SABnzbd.
func (s *SAB) Settings() (map[string]any, error) {
	j, err := s.get(map[string]string{"mode": "get_config"})
	if err != nil {
		return nil, err
	}
	return sub(j, "config"), nil
}

// Settings are the settings of qBittorrent.
func (q *QBit) Settings() (map[string]any, error) {
	b, err := q.get("app/preferences", nil)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(b, &m)
}

// Recheck compares what was received with what the torrent announces: only the damaged pieces are downloaded again.
func (q *QBit) Recheck(h string) error {
	if h == "" || h == "all" {
		return nil
	}
	_, err := q.postForm("torrents/recheck", url.Values{"hashes": {h}})
	return err
}

// Read asks one page of the player.
func (p *Player) Read(what string, out any) error { return p.get(what, out) }

// Read asks one page of Seerr.
func (s *Seerr) Read(what string, out any) error { return s.do("GET", what, nil, out) }
