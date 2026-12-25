package web

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	_ = os.Setenv("AUDIOGRAFT_HOSTS", "example.com") // the name httptest gives to its requests
	os.Exit(m.Run())
}
