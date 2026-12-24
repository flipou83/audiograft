package clients

import "regexp"

var secretParam = regexp.MustCompile(`(?i)((?:apikey|api_key|passkey|password|token)(?:=|%3D))[^&\s"'%]+`)

// Redact hides keys and passwords written inside an address, so that a journal line or an error report can be copied
// to someone else without giving them access to anything.
func Redact(s string) string { return secretParam.ReplaceAllString(s, "${1}***") }
