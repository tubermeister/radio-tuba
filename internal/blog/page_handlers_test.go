package blog

import (
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"radio-tuba/internal/store"
)

// Relies on the TestMain (chdir to the module root) already declared in
// posts_bench_test.go, since real template files are needed here.

func testPages(t *testing.T, cache map[string]PostPageData) Pages {
	t.Helper()
	indexTmpl, err := ParseTemplate("web/index.html")
	if err != nil {
		t.Fatalf("failed to parse index template: %v", err)
	}
	postTmpl, err := ParseTemplate("web/view_post.html")
	if err != nil {
		t.Fatalf("failed to parse post template: %v", err)
	}
	notFoundTmpl, err := ParseTemplate("web/404.html")
	if err != nil {
		t.Fatalf("failed to parse 404 template: %v", err)
	}
	return Pages{
		ParsedIndex:    indexTmpl,
		ParsedPost:     postTmpl,
		ParsedNotFound: notFoundTmpl,
		PostCache:      cache,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func fakePostCache(n int) map[string]PostPageData {
	cache := make(map[string]PostPageData, n)
	for i := 0; i < n; i++ {
		slug := fmt.Sprintf("post-%02d", i)
		cache[slug] = PostPageData{
			Post: store.Post{
				Slug:      slug,
				Title:     fmt.Sprintf("Post %d", i),
				CreatedAt: time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC),
			},
			HTMLBody: template.HTML("<p>body</p>"),
		}
	}
	return cache
}

// Directly exercises the slice-bounds panics we found and fixed: offset+limit
// running past len(allPosts), a page number so big that (page-1)*5 wrapped
// round to a negative number, and negative/zero/non-numeric page values. A
// panic fails the test, since RenderHome is called directly, with no server
// to recover it.
func TestRenderHome_PaginationBounds(t *testing.T) {
	stuff := testPages(t, fakePostCache(11)) // 3 pages

	tests := []struct {
		name       string
		query      string
		wantStatus int
	}{
		{"first page", "", http.StatusOK},
		{"last page", "?page=3", http.StatusOK},
		{"page past the last is a 404", "?page=4", http.StatusNotFound},
		{"page far past the last is a 404", "?page=100", http.StatusNotFound},
		// (1844674407370955163-1)*5 is just over the biggest int, so it
		// wrapped round to a large negative number.
		{"page that overflowed the offset is a 404", "?page=1844674407370955163", http.StatusNotFound},
		// Too big for an int at all: Atoi fails, but also returns the
		// biggest int, which the old code went on to use.
		{"page too big for an int falls back to page one", "?page=99999999999999999999", http.StatusOK},
		{"page zero falls back to page one", "?page=0", http.StatusOK},
		{"negative page falls back to page one", "?page=-5", http.StatusOK},
		{"non-numeric page falls back to page one", "?page=banana", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/"+tt.query, nil)
			rr := httptest.NewRecorder()

			stuff.RenderHome(rr, req)

			if rr.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d, body: %s", rr.Code, tt.wantStatus, rr.Body.String())
			}
		})
	}
}

// pageLinks returns the page each of the Newer and Older links goes to, by
// the link's text. A link that isn't there isn't in the map.
func pageLinks(body string) map[string]string {
	links := map[string]string{}
	for _, m := range regexp.MustCompile(`href="/\?page=(\d+)" class="btn">(← Newer|Older →)</a>`).FindAllStringSubmatch(body, -1) {
		links[m[2]] = m[1]
	}
	return links
}

// Newer only where there are newer posts, and Older only where there are
// older ones: never a link to a page with nothing on it.
func TestRenderHome_PageLinks(t *testing.T) {
	tests := []struct {
		name  string
		posts int
		page  int
		want  map[string]string
	}{
		{"first of three pages", 11, 1, map[string]string{"Older →": "2"}},
		{"middle page", 11, 2, map[string]string{"← Newer": "1", "Older →": "3"}},
		{"last page", 11, 3, map[string]string{"← Newer": "2"}},
		// 10 posts fill two pages exactly. Here the old code offered an
		// Older link to an empty page 3.
		{"last page, exactly full", 10, 2, map[string]string{"← Newer": "1"}},
		{"only page", 3, 1, map[string]string{}},
		{"no posts at all", 0, 1, map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stuff := testPages(t, fakePostCache(tt.posts))
			rr := httptest.NewRecorder()
			stuff.RenderHome(rr, httptest.NewRequest("GET", fmt.Sprintf("/?page=%d", tt.page), nil))

			if got := pageLinks(rr.Body.String()); !maps.Equal(got, tt.want) {
				t.Errorf("links = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestRenderHome_EmptyCache(t *testing.T) {
	stuff := testPages(t, fakePostCache(0))
	req := httptest.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()

	stuff.RenderHome(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "No posts found") {
		t.Errorf("expected empty-state message, got: %s", rr.Body.String())
	}
}

// postLinks returns the slugs of the posts a page links to, in page order.
func postLinks(body string) []string {
	var slugs []string
	for _, m := range regexp.MustCompile(`href="/posts/([^"]+)"`).FindAllStringSubmatch(body, -1) {
		slugs = append(slugs, m[1])
	}
	return slugs
}

// Newest first, five to a page, and a pinned post goes first on page one
// however old it is (fakePostCache makes post-00 the oldest).
func TestRenderHome_Order(t *testing.T) {
	tests := []struct {
		name      string
		pin       string // slug to pin, or "" for none
		wantPage1 []string
		wantPage3 []string
	}{
		{
			name:      "newest first",
			wantPage1: []string{"post-10", "post-09", "post-08", "post-07", "post-06"},
			wantPage3: []string{"post-00"},
		},
		{
			name:      "pinned post first",
			pin:       "post-00",
			wantPage1: []string{"post-00", "post-10", "post-09", "post-08", "post-07"},
			wantPage3: []string{"post-01"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := fakePostCache(11)
			if tt.pin != "" {
				pageData := cache[tt.pin]
				pageData.Post.Pinned = true
				cache[tt.pin] = pageData
			}
			stuff := testPages(t, cache)

			for page, want := range map[int][]string{1: tt.wantPage1, 3: tt.wantPage3} {
				req := httptest.NewRequest("GET", fmt.Sprintf("/?page=%d", page), nil)
				rr := httptest.NewRecorder()
				stuff.RenderHome(rr, req)
				if got := postLinks(rr.Body.String()); !slices.Equal(got, want) {
					t.Errorf("page %d = %v, want %v", page, got, want)
				}
			}
		})
	}
}

// The player is in the layout's footer, so every kind of page has it. Every
// page needs htmx too: a page without it would load links the ordinary way,
// and stop the music.
func TestEveryPageHasThePlayer(t *testing.T) {
	stuff := testPages(t, fakePostCache(11))
	post := httptest.NewRequest("GET", "/posts/post-00", nil)
	post.SetPathValue("postSlug", "post-00")

	pages := []struct {
		name   string
		render http.HandlerFunc
		req    *http.Request
	}{
		{"home", stuff.RenderHome, httptest.NewRequest("GET", "/", nil)},
		{"home, page 2", stuff.RenderHome, httptest.NewRequest("GET", "/?page=2", nil)},
		{"a post", stuff.RenderViewPost, post},
		{"404", stuff.RenderNotFound, httptest.NewRequest("GET", "/nonsense", nil)},
	}
	for _, page := range pages {
		rr := httptest.NewRecorder()
		page.render(rr, page.req)
		body := rr.Body.String()
		for _, want := range []string{
			`id="tune"`,              // the player's button
			`src="/static/radio.js"`, // the script that drives it
			`src="/static/htmx-`,     // htmx
			`hx-boost="true"`,        // links swap pages, not load them
			`<main hx-history-elt>`,  // Back restores only <main>
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s has no %s", page.name, want)
			}
		}
	}
}

func TestRenderViewPost_CacheHit(t *testing.T) {
	stuff := testPages(t, fakePostCache(1))
	req := httptest.NewRequest("GET", "/posts/post-00", nil)
	req.SetPathValue("postSlug", "post-00")
	rr := httptest.NewRecorder()

	stuff.RenderViewPost(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "Post 0") {
		t.Errorf("expected post title in body, got: %s", rr.Body.String())
	}
}

func TestRenderViewPost_CacheMiss(t *testing.T) {
	stuff := testPages(t, fakePostCache(1))
	req := httptest.NewRequest("GET", "/posts/does-not-exist", nil)
	req.SetPathValue("postSlug", "does-not-exist")
	rr := httptest.NewRecorder()

	stuff.RenderViewPost(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rr.Code)
	}
}

func TestRenderNotFound(t *testing.T) {
	stuff := testPages(t, fakePostCache(0))
	req := httptest.NewRequest("GET", "/nonsense", nil)
	rr := httptest.NewRecorder()

	stuff.RenderNotFound(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rr.Code)
	}
}

// Same relative-path caveat as internal/store: templates are parsed with
// hardcoded "web/..." paths, so these benchmarks need the process's working
// directory to be the module root.
func TestMain(m *testing.M) {
	if err := os.Chdir("../.."); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

const sampleMarkdown = `# A Sample Post

This is a **benchmark** post with some _representative_ content, including a [link](https://example.com) and a short list:

- one
- two
- three

A closing paragraph to round things out.
`

// Validates (or invalidates) the "goldmark+bluemonday is cheap enough not
// to bother caching" claim from earlier in the conversation.
func BenchmarkProcessMarkdown(b *testing.B) {
	for i := 0; i < b.N; i++ {
		processMarkdown(sampleMarkdown)
	}
}

// Baseline reference point only: what re-parsing on every request used to
// cost, before templates were cached. Not a real code path anymore.
func BenchmarkTemplateParseAndExecute(b *testing.B) {
	data := PostPageData{
		Post:     store.Post{Title: "Bench Post", Slug: "bench-post"},
		HTMLBody: template.HTML("<p>rendered body</p>"),
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tmpl, err := ParseTemplate("web/view_post.html")
		if err != nil {
			b.Fatal(err)
		}
		if err := tmpl.ExecuteTemplate(io.Discard, "layout", data); err != nil {
			b.Fatal(err)
		}
	}
}

// Simulates a single execute against an already-parsed template.
func BenchmarkTemplateExecuteOnly(b *testing.B) {
	tmpl, err := ParseTemplate("web/view_post.html")
	if err != nil {
		b.Fatal(err)
	}
	data := PostPageData{
		Post:     store.Post{Title: "Bench Post", Slug: "bench-post"},
		HTMLBody: template.HTML("<p>rendered body</p>"),
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := tmpl.ExecuteTemplate(io.Discard, "layout", data); err != nil {
			b.Fatal(err)
		}
	}
}

// End-to-end against the real, current handler: ImportantThings.RenderViewPost,
// with templates parsed once and the post cache filled outside the timed
// loop, matching how main.go actually builds it now (a cache hit).
func BenchmarkRenderViewPost(b *testing.B) {
	postTmpl, err := ParseTemplate("web/view_post.html")
	if err != nil {
		b.Fatal(err)
	}
	notFoundTmpl, err := ParseTemplate("web/404.html")
	if err != nil {
		b.Fatal(err)
	}
	cache, err := FillCache("content/posts/")
	if err != nil {
		b.Fatal(err)
	}
	stuff := Pages{
		ParsedPost:     postTmpl,
		ParsedNotFound: notFoundTmpl,
		PostCache:      cache,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest("GET", "/posts/test-post", nil)
		req.SetPathValue("postSlug", "test-post")
		rr := httptest.NewRecorder()
		stuff.RenderViewPost(rr, req)
	}
}
