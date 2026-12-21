package web

import (
	"regexp"
	"testing"
)

func TestReleaseNumberIsSimple(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+$`).MatchString(Release) {
		t.Fatalf("the version number must look like 1.53, got %q", Release)
	}
}
