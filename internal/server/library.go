package server

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/arjunmahishi/tinyapps/internal/core"
)

func (s *Server) serveLibrary(w http.ResponseWriter, _ *http.Request) {
	groups, err := core.DiscoverPages(s.web.FS())
	if err != nil {
		log.Printf("discover pages: %v", err)
	}
	var data libraryData
	var rootItems []core.Page
	for _, folder := range groups {
		if len(folder.Parts) == 0 {
			rootItems = folder.Pages
			continue
		}
		items := make([]cardView, 0, len(folder.Pages))
		appCount := 0
		for _, item := range folder.Pages {
			if item.Kind == core.KindApps {
				appCount++
			}
			items = append(items, cardView{Kind: item.Kind, Ref: item.Ref, Label: titleCase(item.Name)})
		}
		var counts []string
		if appCount > 0 {
			counts = append(counts, plural(appCount, "app", "apps"))
		}
		if artifacts := len(items) - appCount; artifacts > 0 {
			counts = append(counts, plural(artifacts, "artifact", "artifacts"))
		}
		labels := make([]string, len(folder.Parts))
		for i, part := range folder.Parts {
			labels[i] = titleCase(part)
		}
		data.Folders = append(data.Folders, folderView{
			Label:   strings.Join(labels, " / "),
			Summary: strings.Join(counts, " · "),
			Items:   items,
		})
	}
	for _, kind := range []string{core.KindApps, core.KindArtifacts} {
		section := sectionView{Kind: kind, Title: titleCase(kind)}
		for _, item := range rootItems {
			if item.Kind == kind {
				section.Items = append(section.Items, cardView{Kind: kind, Ref: item.Ref, Label: titleCase(item.Name)})
			}
		}
		data.RootSections = append(data.RootSections, section)
	}
	var out bytes.Buffer
	if err := s.library.Execute(&out, data); err != nil {
		s.writeServerError(w, err)
		return
	}
	writePage(w, http.StatusOK, out.Bytes(), "")
}

func plural(count int, singular, plural string) string {
	word := singular
	if count != 1 {
		word = plural
	}
	return fmt.Sprintf("%d %s", count, word)
}

func titleCase(value string) string {
	runes := []rune(value)
	upperNext := true
	for i, r := range runes {
		if upperNext && r >= 'a' && r <= 'z' {
			runes[i] = r - 'a' + 'A'
		}
		upperNext = !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	}
	return string(runes)
}

type cardView struct {
	Kind  string
	Ref   string
	Label string
}

type sectionView struct {
	Kind  string
	Title string
	Items []cardView
}

type folderView struct {
	Label   string
	Summary string
	Items   []cardView
}

type libraryData struct {
	Folders      []folderView
	RootSections []sectionView
}
