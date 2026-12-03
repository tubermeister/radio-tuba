package site

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"os"
	"strings"
)

// securityHeaders sets security response headers on every response
// before handing the request on to the next handler
func securityHeaders(next http.Handler, csp string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")

		// don't let anything embed

		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")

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
	// The last three don't fall back to default-src, so each is spelt out:
	// no <base> tag may change where the page's links lead, forms may only
	// send to this site, and no site may show these pages in a frame (the
	// modern form of X-Frame-Options).
	return "default-src 'self'; " +
		"style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		"base-uri 'none'; form-action 'self'; frame-ancestors 'none'", nil
}
