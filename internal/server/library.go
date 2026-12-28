package server

import (
	"bytes"
	"fmt"
	"net/http"
	"path"
	"sort"
	"strings"

	"github.com/arjunmahishi/tinyapps/internal/core"
)

func (s *Server) serveLibrary(w http.ResponseWriter, _ *http.Request) {
	rootItems, folders := s.discover()
	data := libraryData{
		Folders: make([]folderView, 0, len(folders)),
	}
	for _, folder := range folders {
		items := make([]cardView, 0, len(folder.items))
		appCount := 0
		for _, item := range folder.items {
			if item.kind == core.KindApps {
				appCount++
			}
			items = append(items, cardView{Kind: item.kind, Ref: item.ref, Label: titleCase(item.name)})
		}
		var counts []string
		if appCount > 0 {
			counts = append(counts, plural(appCount, "app", "apps"))
		}
		if artifacts := len(items) - appCount; artifacts > 0 {
			counts = append(counts, plural(artifacts, "artifact", "artifacts"))
		}
		labels := make([]string, len(folder.parts))
		for i, part := range folder.parts {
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
			if item.kind == kind {
				section.Items = append(section.Items, cardView{Kind: kind, Ref: item.ref, Label: titleCase(item.name)})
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

type item struct {
	kind string
	name string
	ref  string
}

type folder struct {
	parts []string
	items []item
}

func (s *Server) discover() ([]item, []folder) {
	rootItems, subfolders := s.scan("", nil)
	var folders []folder
	var walk func(string, []string)
	walk = func(base string, parts []string) {
		items, subs := s.scan(base, parts)
		if len(items) > 0 {
			folders = append(folders, folder{parts: append([]string(nil), parts...), items: items})
		}
		for _, sub := range subs {
			walk(path.Join(base, sub), append(parts, sub))
		}
	}
	sort.Strings(subfolders)
	for _, sub := range subfolders {
		walk(sub, []string{sub})
	}
	return rootItems, folders
}

func (s *Server) scan(base string, parts []string) ([]item, []string) {
	var items []item
	for _, kind := range []string{core.KindApps, core.KindArtifacts} {
		dir, err := s.web.Open(path.Join(base, kind))
		if err != nil {
			continue
		}
		entries, err := dir.ReadDir(-1)
		dir.Close()
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".html") {
				continue
			}
			name := strings.TrimSuffix(entry.Name(), ".html")
			refParts := append(append([]string(nil), parts...), name)
			if _, ok := core.ParseRef(strings.Join(refParts, "/")); !ok {
				continue
			}
			items = append(items, item{kind: kind, name: name, ref: strings.Join(refParts, "/")})
		}
	}

	dir, err := s.web.Open(baseOrDot(base))
	if err != nil {
		return items, nil
	}
	entries, err := dir.ReadDir(-1)
	dir.Close()
	if err != nil {
		return items, nil
	}
	var subfolders []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if _, ok := core.ParseRef(name + "/probe"); !ok {
			continue
		}
		subfolders = append(subfolders, name)
	}
	sort.Strings(subfolders)
	return items, subfolders
}

func baseOrDot(base string) string {
	if base == "" {
		return "."
	}
	return base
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
