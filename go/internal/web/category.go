package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

// categoryTaken refuses a download category that Radarr or Sonarr use for themselves: the disk cleanup empties
// Audiograft's own category, so theirs would be emptied too. Only asked when the category really changes.
func (s *Server) categoryTaken(body config.Map) string {
	cfg := s.Cfg.Get()
	var changed []string
	in := map[string]any{}
	for _, k := range []string{"sabnzbd", "qbittorrent", "qbittorrent2"} {
		in[k] = body[k]
	}
	more, _ := body["clients"].(config.Map)
	for id, v := range more {
		in["clients."+id] = v
	}
	for k, v := range in {
		sec, _ := v.(config.Map)
		if v, ok := sec["category"].(string); ok && !strings.EqualFold(strings.TrimSpace(v), strings.TrimSpace(config.Str(cfg, k+".category"))) {
			changed = append(changed, strings.TrimSpace(v))
		}
	}
	if len(changed) == 0 {
		return ""
	}
	for _, app := range []string{"radarr", "sonarr"} {
		if !config.Bool(cfg, app+".enabled") || config.Str(cfg, app+".url") == "" {
			continue
		}
		var raw json.RawMessage
		if s.NewArr(app, config.Str(cfg, app+".url"), config.Str(cfg, app+".api_key")).Req("GET", "downloadclient", nil, nil, 8*time.Second, &raw) != nil {
			continue
		}
		l, err := clients.ParseDownloadClients(raw)
		if err != nil {
			continue
		}
		for _, dc := range l {
			for _, v := range changed {
				if v != "" && strings.EqualFold(v, dc.Category) {
					return fmt.Sprintf("The category '%s' is the one %s uses: the disk cleanup would delete its downloads. Choose a name of its own, 'audiograft' for example.", v, strings.ToUpper(app[:1])+app[1:])
				}
			}
		}
	}
	return ""
}
