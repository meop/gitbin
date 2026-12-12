// Package httpc is what gitbin's providers share to talk to a host's API: its errors, a transport that keeps a token to
// its host, caches for conditional requests and stops a rate-limited host's work, and the redirect rule.
package httpc

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var (
	ErrRateLimited = errors.New("rate limited")
	ErrAuthFailed  = errors.New("the host turned the token away")
	ErrNotFound    = errors.New("not found")
)

// RateLimitError is a host turning requests away for their number. Every later request to the host gets it until
// Reset, without being sent.
type RateLimitError struct {
	Host string
	// Reset is when the host takes requests again; zero when it did not say.
	Reset time.Time
	// Token is whether a token was sent, which decides whether to suggest one.
	Token bool
}

func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

func (e *RateLimitError) Error() string {
	msg := e.Host + " rate limit reached"
	if e.Reset.IsZero() {
		msg += "; try again later"
	} else {
		wait := max(time.Until(e.Reset).Round(time.Second), 0)
		msg += fmt.Sprintf("; it resets at %s (in %s)", e.Reset.Local().Format("15:04:05 MST"), wait)
	}
	if !e.Token {
		msg += "; a token raises the limit: run `gitbin auth login " + e.Host + "`"
	}
	return msg
}

// ResetTime is when h says the limit resets: Retry-After, else X-RateLimit-Reset or RateLimit-Reset. Zero when none is
// there.
func ResetTime(h http.Header, now time.Time) time.Time {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return now.Add(time.Duration(secs) * time.Second)
		}
		if t, err := http.ParseTime(v); err == nil {
			return t
		}
	}
	for _, name := range []string{"X-RateLimit-Reset", "RateLimit-Reset"} {
		if secs, err := strconv.ParseInt(strings.TrimSpace(h.Get(name)), 10, 64); err == nil && secs > 0 {
			return time.Unix(secs, 0)
		}
	}
	return time.Time{}
}

// Exhausted says whether h reports no requests left in the window.
func Exhausted(h http.Header) bool {
	return h.Get("X-RateLimit-Remaining") == "0" || h.Get("RateLimit-Remaining") == "0"
}

// Limited says whether a response is a rate limit: a 429, or a 403 that says so.
func Limited(code int, h http.Header, text string) bool {
	switch code {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return Exhausted(h) || h.Get("Retry-After") != "" || strings.Contains(strings.ToLower(text), "rate limit")
	}
	return false
}

// StatusError says what a failed response means. token is whether one was sent.
func StatusError(host string, token bool, code int, h http.Header, path, message string) error {
	if message == "" {
		message = http.StatusText(code)
	}
	what := fmt.Sprintf("HTTP %d: %s (%s)", code, message, path)
	switch {
	case Limited(code, h, message):
		return &RateLimitError{Host: host, Reset: ResetTime(h, time.Now()), Token: token}
	case code == http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", ErrAuthFailed, what)
	case code == http.StatusNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, what)
	}
	return errors.New(what)
}
