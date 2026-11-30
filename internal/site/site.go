package site

import (
	"log/slog"
	"net/http"
	"radio-tuba/internal/blog"

	"golang.org/x/time/rate"
)

// Config is what New needs to know.
type Config struct {
	PostsDir string
	BaseURL  string
	Logger   *slog.Logger
}

// Allows a steady 1000 requests/second across all visitors, with bursts of up to 1000.
var limiter = rate.NewLimiter(1000, 1000)

// New reads everything the site serves (templates, posts, stylesheet),
// builds the feed, and returns the whole site as one handler, with radio
// mounted under /radio/. It fails if any of them can't be read.
func New(cfg Config, radio http.Handler) (http.Handler, error) {
	// Parse templates and render every post once at startup, so serving a
	// request is just a map lookup plus executing an already-parsed template.
	indexTemplate, err := blog.ParseTemplate("web/index.html")
	if err != nil {
		return nil, err
	}

	postTemplate, err := blog.ParseTemplate("web/view_post.html")
	if err != nil {
		return nil, err
	}
	notFoundTemplate, err := blog.ParseTemplate("web/404.html")
	if err != nil {
		return nil, err
	}

	cache, err := blog.FillCache(cfg.PostsDir)
	if err != nil {
		return nil, err
	}

	pages := blog.Pages{
		Logger:         cfg.Logger,
		ParsedIndex:    indexTemplate,
		ParsedPost:     postTemplate,
		ParsedNotFound: notFoundTemplate,
		PostCache:      cache,
	}

	feed, err := blog.BuildFeed(cache, cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	csp, err := contentSecurityPolicy(blog.StylesheetPath)
	if err != nil {
		return nil, err
	}

	mux := routes(pages, feed, radio)

	return limit(securityHeaders(mux, csp), limiter), nil

}
