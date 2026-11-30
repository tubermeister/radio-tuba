package blog

import (
	"cmp"
	"html/template"
	"log/slog"
	"net/http"
	"radio-tuba/internal/store"
	"slices"
	"strconv"
	"strings"
)

const (
	BlogsPerPage = 5
)

type PostPageData struct {
	Post     store.Post
	HTMLBody template.HTML
}

type IndexPageData struct {
	Posts    []store.Post
	PrevPage int
	NextPage int
}

type Pages struct {
	ParsedIndex    *template.Template
	ParsedPost     *template.Template
	ParsedNotFound *template.Template

	Logger    *slog.Logger
	PostCache map[string]PostPageData
}

// Render home renders the home page, the list of posts (5 a page) with
// links to the pages either side. Any page past the last page is a 404.
func (p Pages) RenderHome(w http.ResponseWriter, r *http.Request) {

	// we don't want to allow too big a page in
	page := 1

	if n, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && n > 0 {
		page = n
	}

	allPosts := make([]store.Post, 0, len(p.PostCache))
	for _, pageData := range p.PostCache {
		allPosts = append(allPosts, pageData.Post)
	}

	// Sort before choosing this page's posts: a map hands back its values in
	// a different order every time.
	slices.SortFunc(allPosts, comparePosts)

	// How many pages the posts fill. Integer division rounds down, so adding
	// perPage-1 first makes it round up. An
	// empty blog still has a page 1, to say there are no posts.
	lastPage := max(1, (len(allPosts)+BlogsPerPage-1)/BlogsPerPage)

	// user input so we should vet here
	if page > lastPage {
		p.RenderNotFound(w, r)
		return
	}

	start := (page - 1) * BlogsPerPage // now at most len(allPosts)
	end := min(start+BlogsPerPage, len(allPosts))

	nextPage := page + 1
	if page == lastPage {
		nextPage = 0 // nothing older
	}

	err := p.ParsedIndex.ExecuteTemplate(w, "layout", IndexPageData{
		Posts:    allPosts[start:end],
		PrevPage: page - 1,
		NextPage: nextPage,
	})

	if err != nil {
		p.Logger.Error("error rending home page", "error:", err.Error(), "path:", r.URL.Path)

		http.Error(w, "error rendering home page", http.StatusInternalServerError)
		return
	}
}

// comparePosts puts the list of posts in order: pinned posts first, then
// newest first. Posts from the same moment are ordered by slug, so the order
// is the same on every request.
func comparePosts(a, b store.Post) int {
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
	p.Logger.Info("method:", r.Method, r.URL.Path)

	w.WriteHeader(http.StatusNotFound)

	err := p.ParsedNotFound.ExecuteTemplate(w, "layout", nil)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)

		return
	}
}

func (p Pages) RenderViewPost(w http.ResponseWriter, r *http.Request) {

	postIDStr := r.PathValue("postSlug")

	if post, ok := p.PostCache[postIDStr]; ok {
		err := p.ParsedPost.ExecuteTemplate(w, "layout", post)
		if err != nil {
			p.Logger.Error("error rending view post", "error:", err.Error(), "path:", r.URL.Path)
			http.Error(w, "couldn't render post", http.StatusInternalServerError)
			return
		}
	} else {

		p.RenderNotFound(w, r)

	}

}
