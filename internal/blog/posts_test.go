package blog

import "testing"

func TestReadPost(t *testing.T) {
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
			dir := t.TempDir()
			writeTestPostFile(t, dir, "test-slug.md", tt.content)

			post, err := readPost("test-slug", dir)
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
