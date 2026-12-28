package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ListedPage is a discovered page with its absolute HTML file path.
type ListedPage struct {
	Page
	File string
}

// ListPages returns the pages under home. An empty kind includes both apps
// and artifacts. A missing web directory is treated as an empty list.
func ListPages(home, kind string) ([]ListedPage, error) {
	if kind != "" && !ValidKind(kind) {
		return nil, fmt.Errorf("invalid kind %q: expected apps or artifacts", kind)
	}

	home, err := filepath.Abs(home)
	if err != nil {
		return nil, fmt.Errorf("resolve absolute home: %w", err)
	}
	web, err := os.OpenRoot(filepath.Join(home, "web"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open web root: %w", err)
	}
	groups, scanErr := DiscoverPages(web.FS())
	if err := errors.Join(scanErr, web.Close()); err != nil {
		return nil, fmt.Errorf("discover pages: %w", err)
	}

	var pages []ListedPage
	for _, group := range groups {
		for _, page := range group.Pages {
			if kind != "" && page.Kind != kind {
				continue
			}
			file, err := PagePath(home, page.Kind, page.Ref)
			if err != nil {
				return nil, err
			}
			pages = append(pages, ListedPage{Page: page, File: file})
		}
	}
	return pages, nil
}
