package core

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	KindApps      = "apps"
	KindArtifacts = "artifacts"
)

var (
	namePattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	reservedFolders = map[string]struct{}{
		"apps":      {},
		"artifacts": {},
		"data":      {},
		"frame":     {},
	}
)

// Ref is a validated app or artifact reference.
type Ref struct {
	Folders []string
	Name    string
}

// ValidKind reports whether kind is a supported item kind.
func ValidKind(kind string) bool {
	return kind == KindApps || kind == KindArtifacts
}

// ParseRef validates a "<folder>/.../<name>" reference.
func ParseRef(raw string) (Ref, bool) {
	parts := strings.Split(raw, "/")
	if len(parts) == 0 {
		return Ref{}, false
	}
	for _, part := range parts {
		if !namePattern.MatchString(part) {
			return Ref{}, false
		}
	}

	folders := parts[:len(parts)-1]
	name := parts[len(parts)-1]
	if name == "frame" {
		return Ref{}, false
	}
	for _, folder := range folders {
		if _, reserved := reservedFolders[folder]; reserved {
			return Ref{}, false
		}
	}

	return Ref{Folders: folders, Name: name}, true
}

func parseName(name string) (Ref, error) {
	ref, ok := ParseRef(name)
	if !ok {
		return Ref{}, fmt.Errorf("invalid name: %s", name)
	}
	return ref, nil
}

// PagePath returns the HTML path for an app or artifact.
func PagePath(home, kind, name string) (string, error) {
	if !ValidKind(kind) {
		return "", fmt.Errorf("invalid kind: %s", kind)
	}
	ref, err := parseName(name)
	if err != nil {
		return "", err
	}

	parts := []string{home, "web"}
	parts = append(parts, ref.Folders...)
	parts = append(parts, kind, ref.Name+".html")
	return filepath.Join(parts...), nil
}

// DBPath returns the SQLite database path for an app.
func DBPath(home, name string) (string, error) {
	ref, err := parseName(name)
	if err != nil {
		return "", err
	}

	parts := []string{home}
	if len(ref.Folders) > 0 {
		parts = append(parts, "web")
		parts = append(parts, ref.Folders...)
	}
	parts = append(parts, "data", ref.Name+".sqlite")
	return filepath.Join(parts...), nil
}

// BlobDir returns the blob directory for an app.
func BlobDir(home, name string) (string, error) {
	path, err := DBPath(home, name)
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSuffix(path, ".sqlite"), "blobs"), nil
}
