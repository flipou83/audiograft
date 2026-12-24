//go:build cgo

package web

import (
	"testing"

	"github.com/flipou83/audiograft/internal/clients"
	"github.com/flipou83/audiograft/internal/config"
)

func TestImportKeepsTheMainClientPasswordsAndCategory(t *testing.T) {
	// Radarr and Sonarr as they answer: passwords hidden, their own categories
	list, err := clients.ParseDownloadClients([]byte(`[
		{"name":"qb B","implementation":"QBittorrent","enable":true,"priority":1,"fields":[{"name":"host","value":"10.0.0.2"},{"name":"port","value":8081},{"name":"username","value":"bob"},{"name":"password","value":"********"},{"name":"movieCategory","value":"radarr4k"}]},
		{"name":"qb A","implementation":"QBittorrent","enable":true,"priority":2,"fields":[{"name":"host","value":"10.0.0.2"},{"name":"port","value":8080},{"name":"username","value":"ann"},{"name":"password","value":"********"}]},
		{"name":"sab","implementation":"Sabnzbd","enable":true,"priority":1,"fields":[{"name":"host","value":"10.0.0.3"},{"name":"port","value":8080},{"name":"apiKey","value":"********"},{"name":"tvCategory","value":"tv"}]},
		{"name":"off","implementation":"QBittorrent","enable":false,"fields":[{"name":"host","value":"10.0.0.9"}]},
		{"name":"qb A again","implementation":"QBittorrent","enable":true,"fields":[{"name":"host","value":"10.0.0.2"},{"name":"port","value":8080}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	cur := config.Map{"qbittorrent": config.Map{"url": "10.0.0.2:8080", "password": "secret", "category": "audiograft"}}
	patch, lines := clientPatch(mergeClients(list), cur)
	main, backup := patch["qbittorrent"].(config.Map), patch["qbittorrent2"].(config.Map)
	if main["url"] != "http://10.0.0.2:8080" || backup["url"] != "http://10.0.0.2:8081" || len(lines) != 3 {
		t.Fatalf("the client already set up stays the main one: %v %v", patch, lines)
	}
	for _, sec := range []config.Map{main, backup, patch["sabnzbd"].(config.Map)} {
		for _, k := range []string{"password", "api_key", "category"} {
			if _, ok := sec[k]; ok {
				t.Fatalf("%s must never be written from these programs: %v", k, sec)
			}
		}
	}
}
