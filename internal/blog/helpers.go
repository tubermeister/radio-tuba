package blog

import (
	"bytes"
	"html/template"

	"github.com/yuin/goldmark"
)

const StylesheetPath = "web/static/style.css"

// parseTemplate parses a page template together with the shared layout and
// the stylesheet the layout inlines.
func parseTemplate(page string) (*template.Template, error) {
	return template.ParseFiles("web/layout.html", page, StylesheetPath)
}

func renderMarkdown(rawMd string) template.HTML {
	// convert Markdown to HTML
	var buf bytes.Buffer
	if err := goldmark.Convert([]byte(rawMd), &buf); err != nil {
		return template.HTML("<p>Error rendering content</p>")
	}

	// cast to template.HTML so the Go template renders it as raw HTML
	return template.HTML(buf.String())
}

// LoadPosts reads every post in dir and renders its Markdown to HTML, ready
// to serve.
func LoadPosts(dir string) ([]PostPageData, error) {
	posts, err := readPosts(dir)
	if err != nil {
		return nil, err
	}

	rendered := make([]PostPageData, 0, len(posts))
	for _, post := range posts {
		rendered = append(rendered, PostPageData{
			Post:     post,
			HTMLBody: renderMarkdown(post.Body),
		})
	}
	return rendered, nil
}
