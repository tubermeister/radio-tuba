package site

import (
	"net/http"
	"radio-tuba/internal/blog"
)

// routes returns a mux with every URL the site answers: its whole public
// surface, in one place.
func routes(pages blog.Pages, feed []byte, radio http.Handler) *http.ServeMux {
	mux := http.NewServeMux()

	staticFiles := http.StripPrefix("/static", http.FileServer(http.Dir("web/static")))
	mux.Handle("/static/", noDirectoryListing(staticFiles, http.HandlerFunc(pages.RenderNotFound)))
	mux.HandleFunc("GET /{$}", pages.RenderHome)
	mux.HandleFunc("GET /posts/{postSlug}", pages.RenderViewPost)
	mux.HandleFunc("GET /feed.xml", blog.FeedHandler(feed))

	// The radio's stream and now-playing events, under /radio/. StripPrefix
	// takes "/radio" off the path first, so the radio sees "/stream" and
	// doesn't need to know where on the site it lives.
	mux.Handle("/radio/", http.StripPrefix("/radio", radio))
	mux.HandleFunc("/", pages.RenderNotFound)

	return mux
}
