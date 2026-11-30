package site

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"strings"

	"golang.org/x/time/rate"
)

const (
	requestsPerSecond = 1000
	requestBurst      = 1000
)

// limit rejects requests with 429 once the global rate limit is exceeded.
// Unlike SecurityMiddleware, a rejected request never reaches the next handler.
func limit(next http.Handler, limiter *rate.Limiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !limiter.Allow() {
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}

		next.ServeHTTP(w, r)
	})

}

// SecurityMiddleware sets security response headers on every response
// before handing the request on to the next handler
func securityHeaders(next http.Handler, csp string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")

		next.ServeHTTP(w, r)
	})
}

// noDirectoryListing serves notFound for any path ending in "/", so
// http.FileServer never shows a browsable index of a directory's files.
func noDirectoryListing(next, notFound http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") {
			notFound.ServeHTTP(w, r)
			return
		}

		next.ServeHTTP(w, r)
	})
}

// contentSecurityPolicy only allows resources from our own origin, plus the
// one inline <style> block identified by its SHA-256 hash. Without the hash,
// browsers would refuse to apply the inlined stylesheet.
func contentSecurityPolicy(stylesheetPath string) (string, error) {
	css, err := os.ReadFile(stylesheetPath)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(css)
	return "default-src 'self'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'", nil
}
