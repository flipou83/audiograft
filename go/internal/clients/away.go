package clients

import (
	"errors"
	"net/http"
	"strings"
)

// ErrAway: the service could not be reached, or was not ready to work (starting, being updated, behind a proxy that
// answers for it, refusing the key). It says nothing about the release that was being asked for.
var ErrAway = errors.New("the service does not answer")

type awayError struct{ error }

func (awayError) Is(target error) bool { return target == ErrAway }
func (e awayError) Unwrap() error      { return e.error }

// away marks an error as "the service is away" (the text does not change).
func away(err error) error { return awayError{err} }

// awayStatus: answers of a service that is starting or of the proxy in front of one that is stopped.
func awayStatus(code int) bool {
	return code == http.StatusBadGateway || code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout || code == http.StatusUnauthorized
}

// keyRefused: SABnzbd answers 200 with this text when the key is wrong.
func keyRefused(msg string) bool { return strings.Contains(strings.ToLower(msg), "api key") }
