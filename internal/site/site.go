package site

import (
	"log/slog"
	"net/http"
	"radio-tuba/internal/blog"
)

// Config is what New needs to know.
type Config struct {
	PostsDir string
	BaseURL  string
	Logger   *slog.Logger
}

// New reads everything the site serves (templates, posts, stylesheet),
// builds the feed, and returns the whole site as one handler, with radio
// mounted under /radio/. It fails if any of them can't be read.
func New(cfg Config, radio http.Handler) (http.Handler, error) {
	// render every post and parse the templates once on boot so serving
	// a request is just finding the post plus executing an already-parsed
	// template
	posts, err := blog.LoadPosts(cfg.PostsDir)
	if err != nil {
		return nil, err
	}
	pages, err := blog.NewPages(posts, cfg.Logger)
	if err != nil {
		return nil, err
	}

	feed, err := blog.BuildFeed(posts, cfg.BaseURL)
	if err != nil {
		return nil, err
	}

	csp, err := contentSecurityPolicy(blog.StylesheetPath)
	if err != nil {
		return nil, err
	}
	// each visitor has a limit of their own
	// how many requests they can hold open and how often

	perVisitor := newVisitors(visitorRate, visitorBurst, visitorMaxOpen) // consts are in ratelimit.go closer to the code they affect
	mux := routes(pages, feed, perVisitor.limitOpen(radio))
	return perVisitor.limitRate(securityHeaders(mux, csp)), nil

}
