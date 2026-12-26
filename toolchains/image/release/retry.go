package release

import (
	"context"
	"strings"
	"time"
)

// Retry calls fn until it returns an error that is not a rate limit, or no
// error. It waits for the next delay between two calls, and it returns the last
// error when no delay remains.
func Retry(ctx context.Context, delays []time.Duration, fn func() error) error {
	err := fn()
	for _, delay := range delays {
		if err == nil || !IsRateLimit(err.Error()) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		err = fn()
	}
	return err
}

// IsRateLimit reports whether an error message of a registry client names the
// HTTP status 429 or its registry error code.
func IsRateLimit(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "toomanyrequests") || strings.Contains(message, "429 too many requests")
}
