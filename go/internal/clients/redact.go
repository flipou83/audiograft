package clients

import "regexp"

var (
	// key=value, in an address (also when it is encoded inside another one)
	secretParam = regexp.MustCompile(`(?i)((?:api_?key|passkey|password|passwd|token|rsskey|torrent_pass|authkey|auth_key|downloadkey|download_key|secret|(?:\?|&|%3F|%26)(?:key|pid|auth|uk|rss)|r)(?:=|%3D))((?:[^&\s"'%]|%(?:[013-9A-F][0-9A-F]|2[0-57-9A-F]))+)`)
	// "key": "value", or Key: value (headers)
	secretField = regexp.MustCompile(`(?i)("?(?:x-api-key|api_?key|passkey|password|passwd|token|rsskey|torrent_pass|secret)"?\s*:\s*"?)([^"\s,}]+)`)
	basicAuth   = regexp.MustCompile(`(?i)\b(basic|bearer)\s+[A-Za-z0-9+/=._~-]{6,}`)
	// a tracker often writes the key in the path itself
	announce = regexp.MustCompile(`(?i)(/)([A-Za-z0-9]{16,})(/announce)|(/announce/)([A-Za-z0-9]{8,})`)
	inPath   = regexp.MustCompile(`(?i)(/(?:dl|download|rss|torrents?)/(?:[^/\s"]{1,40}/)*?)([0-9a-f]{32,64})\b`)
)

// Redact hides keys and passwords written inside an address, a header or an answer, so that a journal line or an error
// report can be copied to someone else without giving them access to anything.
func Redact(s string) string {
	s = secretParam.ReplaceAllStringFunc(s, func(m string) string {
		p := secretParam.FindStringSubmatch(m)
		if len(p[1]) <= 4 && len(p[2]) < 16 { // "r=" is the key of some indexers, but also an ordinary letter
			return m
		}
		return p[1] + "***"
	})
	s = secretField.ReplaceAllString(s, "${1}***")
	s = basicAuth.ReplaceAllString(s, "${1} ***")
	s = inPath.ReplaceAllString(s, "${1}***")
	return announce.ReplaceAllString(s, "${1}${4}***${3}")
}
