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
)

// Templates and the real posts are read by relative "web/..." paths, so every
// test and benchmark in this package needs the process's working directory
// to be the module root. A package can only have one TestMain, so this one
// does it for them all.
func TestMain(m *testing.M) {
	if err := os.Chdir("../.."); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// testPages builds Pages the way the site does, from posts made in memory.
func testPages(t *testing.T, posts []PostPageData) Pages {
	t.Helper()
	pages, err := NewPages(posts, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return pages
}

// fakePosts makes n posts, oldest first: post-00 is dated 1 January 2026,
// and each one after it a day later.
func fakePosts(n int) []PostPageData {
	posts := make([]PostPageData, n)
	for i := range posts {
		slug := fmt.Sprintf("post-%02d", i)
		posts[i] = PostPageData{
			Post: Post{
				Slug:      slug,
				Title:     fmt.Sprintf("Post %d", i),
				CreatedAt: time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC),
			},
			HTMLBody: template.HTML("<p>body</p>"),
		}
	}
	return posts
}

// Directly exercises the slice-bounds panics we found and fixed: a page
// number so big that (page-1)*5 wrapped round to a negative number, and
// negative/zero/non-numeric page values. A panic fails the test, since
// RenderHome is called directly, with no server to recover it.
func TestRenderHome_PaginationBounds(t *testing.T) {
	pages := testPages(t, fakePosts(11)) // 3 pages

	tests := []struct {
		name       string
		query      string
		wantStatus int
	}{
		{"page past the last is a 404", "?page=4", http.StatusNotFound},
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

			pages.RenderHome(rr, req)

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
			pages := testPages(t, fakePosts(tt.posts))
			rr := httptest.NewRecorder()
			pages.RenderHome(rr, httptest.NewRequest("GET", fmt.Sprintf("/?page=%d", tt.page), nil))

			// The status too: a 404 page has no links either, so without it a
			// page that failed to load would pass as one with no links.
			if rr.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rr.Code)
			}
			if got := pageLinks(rr.Body.String()); !maps.Equal(got, tt.want) {
				t.Errorf("links = %v, want %v", got, tt.want)
			}
		})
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
// however old it is (fakePosts makes post-00 the oldest).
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
			posts := fakePosts(11)
			for i := range posts {
				if posts[i].Post.Slug == tt.pin {
					posts[i].Post.Pinned = true
				}
			}
			pages := testPages(t, posts)

			for page, want := range map[int][]string{1: tt.wantPage1, 3: tt.wantPage3} {
				req := httptest.NewRequest("GET", fmt.Sprintf("/?page=%d", page), nil)
				rr := httptest.NewRecorder()
				pages.RenderHome(rr, req)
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
	pages := testPages(t, fakePosts(11))
	post := httptest.NewRequest("GET", "/posts/post-00", nil)
	post.SetPathValue("postSlug", "post-00")

	pageKinds := []struct {
		name   string
		render http.HandlerFunc
		req    *http.Request
	}{
		{"home", pages.RenderHome, httptest.NewRequest("GET", "/", nil)},
		{"home, page 2", pages.RenderHome, httptest.NewRequest("GET", "/?page=2", nil)},
		{"a post", pages.RenderViewPost, post},
		{"404", pages.RenderNotFound, httptest.NewRequest("GET", "/nonsense", nil)},
	}
	for _, page := range pageKinds {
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

// A post renders with its title, and a slug no post has gets the 404 page.
func TestRenderViewPost(t *testing.T) {
	pages := testPages(t, fakePosts(1))

	tests := []struct {
		slug     string
		wantCode int
		wantText string
	}{
		{"post-00", http.StatusOK, "Post 0"},
		{"does-not-exist", http.StatusNotFound, "<h1>404</h1>"},
	}
	for _, tt := range tests {
		req := httptest.NewRequest("GET", "/posts/"+tt.slug, nil)
		req.SetPathValue("postSlug", tt.slug)
		rr := httptest.NewRecorder()

		pages.RenderViewPost(rr, req)

		if rr.Code != tt.wantCode || !strings.Contains(rr.Body.String(), tt.wantText) {
			t.Errorf("%s: status %d, want %d with %q in the page", tt.slug, rr.Code, tt.wantCode, tt.wantText)
		}
	}
}

// End-to-end against the real, current handler: Pages.RenderViewPost, with
// the real posts loaded and the templates parsed outside the timed loop, the
// way site.New does it.
func BenchmarkRenderViewPost(b *testing.B) {
	posts, err := LoadPosts("web/content/posts")
	if err != nil {
		b.Fatal(err)
	}
	pages, err := NewPages(posts, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		b.Fatal(err)
	}

	for b.Loop() {
		req := httptest.NewRequest("GET", "/posts/test-post", nil)
		req.SetPathValue("postSlug", "test-post")
		rr := httptest.NewRecorder()
		pages.RenderViewPost(rr, req)
	}
}
