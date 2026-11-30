package blog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcessMarkdown(t *testing.T) {
	html := string(processMarkdown("# Heading\n\nSome **bold** text."))
	if !strings.Contains(html, "<h1>Heading</h1>") {
		t.Errorf("expected rendered heading, got: %s", html)
	}
	if !strings.Contains(html, "<strong>bold</strong>") {
		t.Errorf("expected rendered bold text, got: %s", html)
	}
}

func TestProcessMarkdown_SanitizesDangerousHTML(t *testing.T) {
	html := string(processMarkdown("Some text <script>alert('xss')</script> more text."))
	if strings.Contains(html, "<script") {
		t.Errorf("expected <script> tag to be stripped, got: %s", html)
	}
}

func writeTestPostFile(t *testing.T, dir, filename, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test post %s: %v", filename, err)
	}
}

func TestFillCache(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	writeTestPostFile(t, dir, "hello.md", `---
{"title":"Hello","date":"2026-01-01T00:00:00Z"}
---
# Hello

Body text.`)

	cache, err := FillCache(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(cache) != 1 {
		t.Fatalf("got %d cache entries, want 1", len(cache))
	}

	entry, ok := cache["hello"]
	if !ok {
		t.Fatal(`expected cache entry for slug "hello"`)
	}
	if entry.Post.Title != "Hello" {
		t.Errorf("Title = %q, want %q", entry.Post.Title, "Hello")
	}
	if !strings.Contains(string(entry.HTMLBody), "<h1>Hello</h1>") {
		t.Errorf("expected rendered HTML body, got: %s", entry.HTMLBody)
	}
}

func TestFillCache_MissingDir(t *testing.T) {
	if _, err := FillCache("/this/does/not/exist/"); err == nil {
		t.Fatal("expected an error for a nonexistent content directory")
	}
}
