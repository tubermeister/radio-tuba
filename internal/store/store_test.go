package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTestPost(t *testing.T, dir, filename, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
		t.Fatalf("failed to write test post %s: %v", filename, err)
	}
}

func TestGetPost(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		wantErr   bool
		wantTitle string
	}{
		{
			name: "valid post",
			content: `---
{"title":"Hello World","date":"2026-01-05T00:00:00Z","draft":false}
---
Body text here.`,
			wantTitle: "Hello World",
		},
		{
			name: "missing closing delimiter",
			content: `---
{"title":"Broken"}
No closing delimiter here`,
			wantErr: true,
		},
		{
			name: "invalid json frontmatter",
			content: `---
{"title": not valid json
---
Body`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir() + string(os.PathSeparator)
			writeTestPost(t, dir, "test-slug.md", tt.content)

			post, err := GetPost("test-slug", dir)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected an error, got none")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if post.Title != tt.wantTitle {
				t.Errorf("Title = %q, want %q", post.Title, tt.wantTitle)
			}
			if post.Slug != "test-slug" {
				t.Errorf("Slug = %q, want %q", post.Slug, "test-slug")
			}
		})
	}
}

func TestGetPost_FileNotFound(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	if _, err := GetPost("does-not-exist", dir); err == nil {
		t.Fatal("expected an error for a missing file, got none")
	}
}

func TestGetPosts(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	writeTestPost(t, dir, "first.md", `---
{"title":"First","date":"2026-01-01T00:00:00Z"}
---
Body one`)
	writeTestPost(t, dir, "second.md", `---
{"title":"Second","date":"2026-02-01T00:00:00Z"}
---
Body two`)

	posts, err := GetPosts(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(posts) != 2 {
		t.Fatalf("got %d posts, want 2", len(posts))
	}

	titles := map[string]bool{}
	for _, p := range posts {
		titles[p.Title] = true
	}
	if !titles["First"] || !titles["Second"] {
		t.Errorf("missing expected posts, got titles: %v", titles)
	}
}

// One broken post stops the blog starting, so the error must say which post
// it was, and still be the JSON decoder's error underneath.
func TestGetPosts_ErrorNamesTheFile(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	writeTestPost(t, dir, "fine.md", `---
{"title":"Fine","date":"2026-01-01T00:00:00Z"}
---
Body`)
	writeTestPost(t, dir, "broken.md", `---
{"title":"Broken",}
---
Body`)

	_, err := GetPosts(dir)
	if err == nil || !strings.Contains(err.Error(), "broken.md") {
		t.Fatalf("error = %v, want one naming broken.md", err)
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) {
		t.Errorf("error = %v, want a *json.SyntaxError inside it", err)
	}
}

func TestGetPosts_EmptyDir(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	posts, err := GetPosts(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(posts) != 0 {
		t.Errorf("got %d posts, want 0", len(posts))
	}
}

// we don't filter by file extension so non-markdown files in the dir break
// everything
func TestGetPosts_IgnoresNonMarkdownFiles(t *testing.T) {
	dir := t.TempDir() + string(os.PathSeparator)
	writeTestPost(t, dir, "real-post.md", `---
{"title":"Real Post","date":"2026-01-01T00:00:00Z"}
---
Body`)
	writeTestPost(t, dir, ".DS_Store", "not a post")

	posts, err := GetPosts(dir)
	if err != nil {
		t.Fatalf("GetPosts should ignore non-.md files, but got error: %v", err)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d posts, want 1 (non-.md files should be skipped)", len(posts))
	}
}
