package release_test

import (
	"errors"
	"testing"
	"time"

	"dagger/image/release"
)

func TestRetry(t *testing.T) {
	t.Parallel()

	errLimit := errors.New("GET https://example.com: TOOMANYREQUESTS: Rate exceeded")
	errOther := errors.New("MANIFEST_UNKNOWN: manifest unknown")

	tcs := map[string]struct {
		results []error
		calls   int
		err     error
	}{
		"success":                {results: []error{nil}, calls: 1},
		"rate limit then passes": {results: []error{errLimit, errLimit, nil}, calls: 3},
		"rate limit persists":    {results: []error{errLimit, errLimit, errLimit}, calls: 3, err: errLimit},
		"other error":            {results: []error{errOther}, calls: 1, err: errOther},
		"other error on retry":   {results: []error{errLimit, errOther}, calls: 2, err: errOther},
	}
	for name, tc := range tcs {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			calls := 0
			err := release.Retry(t.Context(), []time.Duration{0, 0}, func() error {
				calls++
				return tc.results[calls-1]
			})
			if !errors.Is(err, tc.err) {
				t.Errorf("Retry() = %v, want %v", err, tc.err)
			}
			if calls != tc.calls {
				t.Errorf("Retry() made %d calls, want %d", calls, tc.calls)
			}
		})
	}
}

func TestIsRateLimit(t *testing.T) {
	t.Parallel()

	tcs := map[string]bool{
		"unexpected status code 429 Too Many Requests: toomanyrequests: Rate exceeded": true,
		"TOOMANYREQUESTS: Data limit exceeded":                                         true,
		"unexpected status code 429 Too Many Requests":                                 true,
		"manifest sha256:429aaa: MANIFEST_UNKNOWN":                                     false,
	}
	for message, want := range tcs {
		if got := release.IsRateLimit(message); got != want {
			t.Errorf("IsRateLimit(%q) = %t, want %t", message, got, want)
		}
	}
}
