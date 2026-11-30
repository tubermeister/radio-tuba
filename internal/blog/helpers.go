package blog

import (
	"bytes"
	"html/template"
	"radio-tuba/internal/store"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
)

const StylesheetPath = "web/static/style.css"

// ParseTemplate parses a page template together with the shared layout and
// the stylesheet the layout inlines.
func ParseTemplate(page string) (*template.Template, error) {
	return template.ParseFiles("web/layout.html", page, StylesheetPath)
}

func processMarkdown(rawMd string) template.HTML {
	// convert Markdown to HTML
	var buf bytes.Buffer
	if err := goldmark.Convert([]byte(rawMd), &buf); err != nil {
		return template.HTML("<p>Error rendering content</p>")
	}

	// sanitize the HTML
	// UGCPolicy allows user-generated content (formatting, links, images) but strips dangerous scripts
	sanitizer := bluemonday.UGCPolicy()
	safeHTML := sanitizer.SanitizeBytes(buf.Bytes())

	// cast to template.HTML so the Go template renders it as raw HTML
	return template.HTML(safeHTML)
}

func FillCache(dir string) (map[string]PostPageData, error) {

	cache := make(map[string]PostPageData)

	posts, err := store.GetPosts(dir)
	if err != nil {
		return nil, err
	}

	for _, post := range posts {
		safeHTML := processMarkdown(post.Body)
		pageData := PostPageData{
			Post:     post,
			HTMLBody: safeHTML,
		}
		cache[post.Slug] = pageData
	}

	return cache, nil
}
