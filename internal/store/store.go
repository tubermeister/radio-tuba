package store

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

// function to get a specific post
func GetPost(slug, dir string) (Post, error) {

	var post Post
	post.Slug = slug
	var fileName strings.Builder

	fileName.WriteString(dir)
	fileName.WriteString(slug)
	fileName.WriteString(".md")

	file, err := os.ReadFile(fileName.String())
	if err != nil {
		return Post{}, err
	}

	text := string(file)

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

// function to get all the posts and send the titles to the index page
func GetPosts(dir string) ([]Post, error) {
	fileCatcher := []Post{}

	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}

	for _, file := range files {

		fileName := file.Name()
		if strings.HasSuffix(fileName, ".md") {
			fileNameNoExt := fileName[:len(fileName)-len(filepath.Ext(fileName))]

			post, err := GetPost(fileNameNoExt, dir)
			if err != nil {
				// Name the file. The JSON decoder's errors don't, and one
				// broken post stops the blog starting, so the error has to
				// say where to look. %w keeps the original error inside
				// this one, for errors.Is and errors.As.
				return nil, fmt.Errorf("%s: %w", fileName, err)
			}
			fileCatcher = append(fileCatcher, post)

		}

	}
	return fileCatcher, nil
}
