package blog

import (
	"cmp"
	"html/template"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

const (
	PostsPerPage = 5
)

type PostPageData struct {
	Post     Post
	HTMLBody template.HTML
}

type IndexPageData struct {
	Posts    []PostPageData
	PrevPage int
	NextPage int
}

type Pages struct {
	indexTemplate    *template.Template
	postTemplate     *template.Template
	notFoundTemplate *template.Template
	logger           *slog.Logger

	posts []PostPageData
}

// NewPages parses the page templates and puts posts in the home page's
// order, ready to serve.
func NewPages(posts []PostPageData, logger *slog.Logger) (Pages, error) {
	indexTmpl, err := parseTemplate("web/index.html")
	if err != nil {
		return Pages{}, err
	}
	postTmpl, err := parseTemplate("web/view_post.html")
	if err != nil {
		return Pages{}, err
	}
	notFoundTmpl, err := parseTemplate("web/404.html")
	if err != nil {
		return Pages{}, err
	}

	posts = slices.Clone(posts)
	slices.SortFunc(posts, func(a, b PostPageData) int {
		return comparePosts(a.Post, b.Post)
	})

	return Pages{
		indexTemplate:    indexTmpl,
		postTemplate:     postTmpl,
		notFoundTemplate: notFoundTmpl,
		logger:           logger,
		posts:            posts,
	}, nil
}

// RenderHome renders the home page, the list of posts (5 a page) with
// links to the pages either side. Any page past the last page is a 404.
func (p Pages) RenderHome(w http.ResponseWriter, r *http.Request) {

	// we don't want to allow too big a page in
	page := 1

	if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && n > 0 {
		page = n
	}

	// integer division rounds down, so adding PostsPerPage-1 first makes it round up
	// an empty blog still has a page 1 to say there are no posts
	lastPage := max(1, (len(p.posts)+PostsPerPage-1)/PostsPerPage)

	// user input so we should vet here
	if page > lastPage {
		p.RenderNotFound(w, r)
		return
	}

	start := (page - 1) * PostsPerPage // now at most len(p.posts)
	end := min(start+PostsPerPage, len(p.posts))

	nextPage := page + 1
	if page == lastPage {
		nextPage = 0 // nothing older
	}

	err := p.indexTemplate.ExecuteTemplate(w, "layout", IndexPageData{
		Posts:    p.posts[start:end],
		PrevPage: page - 1,
		NextPage: nextPage,
	})

	if err != nil {
		p.logger.Error("error rendering home page", "error", err, "path", r.URL.Path)

		http.Error(w, "error rendering home page", http.StatusInternalServerError)
		return
	}
}

// comparePosts puts the list of posts in order: pinned posts first, then
// newest first. Posts from the same moment are ordered by slug, so the order
// is the same on every request.
func comparePosts(a, b Post) int {
	if a.Pinned != b.Pinned {
		if a.Pinned {
			return -1 // a goes first
		}
		return 1
	}
	return cmp.Or(
		b.CreatedAt.Compare(a.CreatedAt), // b compared with a: newest first
		strings.Compare(a.Slug, b.Slug),
	)
}

func (p Pages) RenderNotFound(w http.ResponseWriter, r *http.Request) {
	// use debug so log doesn't get overrun with bots chancing their luck on non-existent addresses
	p.logger.Debug("page not found", "method", r.Method, "path", r.URL.Path)

	w.WriteHeader(http.StatusNotFound)

	err := p.notFoundTemplate.ExecuteTemplate(w, "layout", nil)
	if err != nil {
		p.logger.Error("error rendering error (404) page, not sure what's up", "error", err, "path", r.URL.Path)
	}
}

// RenderViewPost renders the post whose slug is in the URL, or the 404 page
// if there's no such post.
func (p Pages) RenderViewPost(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("postSlug")

	// get the post's position in p.posts, or -1 if no post
	// has this slug
	i := slices.IndexFunc(p.posts, func(post PostPageData) bool {
		return post.Post.Slug == slug
	})
	if i == -1 {
		p.RenderNotFound(w, r)
		return
	}

	err := p.postTemplate.ExecuteTemplate(w, "layout", p.posts[i])
	if err != nil {
		p.logger.Error("error rendering post", "error", err, "path", r.URL.Path)
		http.Error(w, "couldn't render post", http.StatusInternalServerError)
	}
}
