package blog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderMarkdown(t *testing.T) {
	html := string(renderMarkdown("# Heading\n\nSome **bold** text."))
	if !strings.Contains(html, "<h1>Heading</h1>") {
		t.Errorf("expected rendered heading, got: %s", html)
	}
	if !strings.Contains(html, "<strong>bold</strong>") {
		t.Errorf("expected rendered bold text, got: %s", html)
	}
}

// goldmark leaves raw HTML out of what it renders unless it's told otherwise.
// With no sanitiser, that's what keeps a <script> in a post off the page.
func TestRenderMarkdown_OmitsRawHTML(t *testing.T) {
	html := string(renderMarkdown("Some text <script>alert('xss')</script> more text."))
	if strings.Contains(html, "<script") {
		t.Errorf("expected the raw <script> to be left out, got: %s", html)
	}
}

const sampleMarkdown = `# A Sample Post

This is a **benchmark** post with some _representative_ content, including a [link](https://example.com) and a short list:

- one
- two
- three

A closing paragraph to round things out.
`

// BenchmarkRenderMarkdown measures turning one post's Markdown into HTML,
// which LoadPosts does once for each post, at startup.
func BenchmarkRenderMarkdown(b *testing.B) {
	for b.Loop() {
		renderMarkdown(sampleMarkdown)
	}
}

func writeTestPostFile(t *testing.T, dir, filename, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test post %s: %v", filename, err)
	}
}

func TestLoadPosts(t *testing.T) {
	dir := t.TempDir()
	writeTestPostFile(t, dir, "hello.md", `---
{"title":"Hello","date":"2026-01-01T00:00:00Z"}
---
# Hello

Body text.`)
	// test for those pesky .ds_store remnants
	writeTestPostFile(t, dir, ".DS_Store", "not a post")

	posts, err := LoadPosts(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d posts, want 1", len(posts))
	}

	got := posts[0]
	if got.Post.Slug != "hello" {
		t.Errorf("Slug = %q, want %q", got.Post.Slug, "hello")
	}
	if got.Post.Title != "Hello" {
		t.Errorf("Title = %q, want %q", got.Post.Title, "Hello")
	}
	if !strings.Contains(string(got.HTMLBody), "<h1>Hello</h1>") {
		t.Errorf("expected rendered HTML body, got: %s", got.HTMLBody)
	}
}

func TestLoadPosts_MissingDir(t *testing.T) {
	if _, err := LoadPosts("/this/does/not/exist/"); err == nil {
		t.Fatal("expected an error for a nonexistent content directory")
	}
}
