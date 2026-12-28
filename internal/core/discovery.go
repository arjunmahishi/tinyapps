package core

import (
	"errors"
	"io/fs"
	"path"
	"strings"
)

// Page identifies a discovered app or artifact.
type Page struct {
	Kind string
	Name string
	Ref  string
}

// PageGroup contains the pages in a single folder, or at the root if Parts is empty.
type PageGroup struct {
	Parts []string
	Pages []Page
}

// DiscoverPages finds pages in a rooted web filesystem. It returns partial
// results if a directory cannot be read. Missing directories are normal.
func DiscoverPages(web fs.FS) ([]PageGroup, error) {
	var groups []PageGroup
	var scanErr error
	readDir := func(name string) []fs.DirEntry {
		entries, err := fs.ReadDir(web, name)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			scanErr = errors.Join(scanErr, err)
		}
		return entries
	}

	var walk func(string, []string)
	walk = func(base string, parts []string) {
		group := PageGroup{Parts: parts}
		for _, kind := range []string{KindApps, KindArtifacts} {
			for _, entry := range readDir(path.Join(base, kind)) {
				name, ok := strings.CutSuffix(entry.Name(), ".html")
				if !ok || !entry.Type().IsRegular() {
					continue
				}
				ref := name
				if len(parts) > 0 {
					ref = base + "/" + name
				}
				if _, ok := ParseRef(ref); !ok {
					continue
				}
				group.Pages = append(group.Pages, Page{Kind: kind, Name: name, Ref: ref})
			}
		}
		if len(group.Pages) > 0 {
			groups = append(groups, group)
		}
		for _, entry := range readDir(base) {
			name := entry.Name()
			if _, ok := ParseRef(name + "/probe"); entry.IsDir() && ok {
				walk(path.Join(base, name), append(append([]string(nil), parts...), name))
			}
		}
	}
	walk(".", nil)
	return groups, scanErr
}
