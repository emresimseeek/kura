// Package servicetest has what tests of the service and of the layers above it
// share.
package servicetest

import (
	"fmt"
	"net/http"
	"testing"
)

// LocalHTTP is for Service.HTTP. It reaches nothing but 127.0.0.1, and a test
// that tries fails, also when the service hides the error.
func LocalHTTP(t testing.TB) *http.Client { return &http.Client{Transport: local{t}} }

type local struct{ t testing.TB }

func (l local) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Hostname() != "127.0.0.1" {
		err := fmt.Errorf("a test tried to reach %s", r.URL.Host)
		l.t.Error(err)
		return nil, err
	}
	return http.DefaultTransport.RoundTrip(r)
}
