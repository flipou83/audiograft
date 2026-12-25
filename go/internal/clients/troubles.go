package clients

import (
	"encoding/json"
	"net/url"
	"time"
)

// Trouble is one warning or error a program wrote in its own log.
type Trouble struct {
	At   time.Time
	Text string
}

// Troubles are the warnings SABnzbd shows in its page.
func (s *SAB) Troubles() (out []Trouble, err error) {
	j, err := s.get(map[string]string{"mode": "warnings"})
	if err != nil {
		return nil, err
	}
	list, _ := j["warnings"].([]any)
	for _, x := range list {
		if m, ok := x.(map[string]any); ok {
			out = append(out, Trouble{time.Unix(int64(toFloat(m["time"])), 0), str(m["text"])})
		}
	}
	return out, nil
}

// Troubles are the warnings of qBittorrent's log.
func (q *QBit) Troubles() (out []Trouble, err error) {
	b, err := q.get("log/main", url.Values{"normal": {"false"}, "info": {"false"}, "warning": {"true"}, "critical": {"true"}, "last_known_id": {"-1"}})
	if err != nil {
		return nil, err
	}
	var l []struct {
		At      int64  `json:"timestamp"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, qerr("the answer is not the one expected")
	}
	for _, x := range l {
		out = append(out, Trouble{time.Unix(x.At, 0), x.Message})
	}
	return out, nil
}
