package clients

import (
	"strings"
	"testing"
)

// An unreachable SABnzbd must not write its key into the error message.
func TestSABErrorsNeverShowTheKey(t *testing.T) {
	s := NewSAB("http://127.0.0.1:1", "TOPSECRET123")
	_, err := s.Version()
	if err == nil || strings.Contains(err.Error(), "TOPSECRET123") {
		t.Fatalf("key shown or no error: %v", err)
	}
	if got := Redact(`Get "http://x/api?apikey=abc123&mode=q": refused; link?name=http%3A%2F%2Fy%3Fapikey%3Dzz9`); strings.Contains(got, "abc123") || strings.Contains(got, "zz9") {
		t.Fatal(got)
	}
}
