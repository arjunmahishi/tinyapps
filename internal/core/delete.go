package core

import (
	"fmt"
	"os"
	"path/filepath"
)

// Delete removes an app or artifact page and, for apps, its database and blobs.
func Delete(home, kind, name string) error {
	page, err := PagePath(home, kind, name)
	if err != nil {
		return err
	}
	singular := "artifact"
	if kind == KindApps {
		singular = "app"
	}
	pageRel, err := filepath.Rel(home, page)
	if err != nil {
		return fmt.Errorf("resolve page path: %w", err)
	}
	var dataPaths []string
	var blobRel string
	if kind == KindApps {
		database, err := DBPath(home, name)
		if err != nil {
			return err
		}
		dbRel, err := filepath.Rel(home, database)
		if err != nil {
			return fmt.Errorf("resolve database path: %w", err)
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			dataPaths = append(dataPaths, dbRel+suffix)
		}
		blobDir, err := BlobDir(home, name)
		if err != nil {
			return err
		}
		blobRel, err = filepath.Rel(home, blobDir)
		if err != nil {
			return fmt.Errorf("resolve blob path: %w", err)
		}
	}

	root, err := os.OpenRoot(home)
	if err != nil {
		return fmt.Errorf("open home: %w", err)
	}
	defer root.Close()

	info, err := root.Lstat(pageRel)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("no such %s: %s", singular, name)
		}
		return fmt.Errorf("inspect %s: %w", pageRel, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("no such %s: %s", singular, name)
	}

	for _, path := range dataPaths {
		if err := root.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
	}
	if kind == KindApps {
		if err := root.RemoveAll(blobRel); err != nil {
			return fmt.Errorf("remove %s: %w", blobRel, err)
		}
	}
	if err := root.Remove(pageRel); err != nil {
		return fmt.Errorf("remove %s: %w", pageRel, err)
	}
	return nil
}
