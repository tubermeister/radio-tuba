package blog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Post struct {
	CreatedAt time.Time `json:"date"`
	Slug      string    `json:"slug"`
	Title     string    `json:"title"`
	Pinned    bool      `json:"pinned"`
	Body      string
}

// readPost reads one post, dir/slug.md: JSON front matter between two ---
// lines, then the Markdown body.
func readPost(slug, dir string) (Post, error) {

	var post Post
	post.Slug = slug

	// join puts exactly one separator between the folder and the file name,
	// whether or not dir already ends in one.
	data, err := os.ReadFile(filepath.Join(dir, slug+".md"))
	if err != nil {
		return Post{}, err
	}

	text := string(data)

	// we're hardcoding the md files to have metadata at the start, if there's an error here you should
	// check the formatting. Bit janky but as is only me can just adhere to convention.
	constituentParts := strings.SplitN(text, "---", 3)
	if len(constituentParts) != 3 {
		return Post{}, fmt.Errorf("you've formatted the front-matter wrong.")
	}

	err = json.Unmarshal([]byte(constituentParts[1]), &post)
	if err != nil {
		return Post{}, err
	}

	post.Body = constituentParts[2]
	return post, nil

}

// readPosts reads every .md file in dir as a post, and skips other files.
func readPosts(dir string) ([]Post, error) {
	posts := []Post{}

	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	for _, file := range files {

		fileName := file.Name()
		if strings.HasSuffix(fileName, ".md") {
			slug := fileName[:len(fileName)-len(filepath.Ext(fileName))]

			post, err := readPost(slug, dir)
			if err != nil {
				// error contains the filename that broke so we can see what went wrong

				return nil, fmt.Errorf("%s: %w", fileName, err)
			}
			posts = append(posts, post)

		}

	}
	return posts, nil
}
