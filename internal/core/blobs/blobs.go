// Package blobs defines content-addressed blob storage for apps.
package blobs

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path/filepath"

	"github.com/arjunmahishi/tinyapps/internal/core"
)

const defaultContentType = "application/octet-stream"

// ValidHash reports whether hash is a lowercase SHA-256 hex digest.
func ValidHash(hash string) bool {
	if len(hash) != 64 {
		return false
	}
	for _, r := range hash {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// Store stores blobs under an app's namespace.
type Store interface {
	Put(app string, content io.Reader, contentType string) (string, error)
	Open(app, hash string) (Blob, error)
	Delete(app, hash string) error
}

// Blob is an open, range-capable read handle.
type Blob interface {
	io.ReadSeekCloser
	ContentType() string
}

type fileBlobs struct {
	home string
	root *os.Root
}

type fileBlob struct {
	*os.File
	contentType string
}

func (b *fileBlob) ContentType() string {
	return b.contentType
}

// NewFileStore opens a filesystem blob store rooted at home.
func NewFileStore(home string) (Store, func() error, error) {
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil, nil, err
	}
	store := &fileBlobs{home: home, root: root}
	return store, root.Close, nil
}

func (s *fileBlobs) blobDir(app string) (string, error) {
	absolute, err := core.BlobDir(s.home, app)
	if err != nil {
		return "", err
	}
	return filepath.Rel(s.home, absolute)
}

func (s *fileBlobs) createTemp(dir string) (string, *os.File, error) {
	for {
		var suffix [16]byte
		if _, err := rand.Read(suffix[:]); err != nil {
			return "", nil, err
		}
		name := filepath.Join(dir, ".upload-"+hex.EncodeToString(suffix[:]))
		file, err := s.root.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			return name, file, nil
		}
		if !os.IsExist(err) {
			return "", nil, err
		}
	}
}

func normalizeContentType(raw string) string {
	mediaType, params, err := mime.ParseMediaType(raw)
	if err != nil {
		return defaultContentType
	}
	if formatted := mime.FormatMediaType(mediaType, params); formatted != "" {
		return formatted
	}
	return defaultContentType
}

// Put streams content into storage and returns its SHA-256 hash.
func (s *fileBlobs) Put(app string, content io.Reader, contentType string) (string, error) {
	dir, err := s.blobDir(app)
	if err != nil {
		return "", err
	}
	if err := s.root.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	staged, file, err := s.createTemp(dir)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = s.root.Remove(staged)
	}()

	digest := sha256.New()
	if _, err := io.Copy(io.MultiWriter(file, digest), content); err != nil {
		_ = file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}

	hash := hex.EncodeToString(digest.Sum(nil))
	target := filepath.Join(dir, hash)
	typeStaged, typeFile, err := s.createTemp(dir)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = s.root.Remove(typeStaged)
	}()
	if _, err := io.WriteString(typeFile, normalizeContentType(contentType)); err != nil {
		_ = typeFile.Close()
		return "", err
	}
	if err := typeFile.Close(); err != nil {
		return "", err
	}

	if err := s.root.Rename(staged, target); err != nil {
		return "", err
	}
	if err := s.root.Rename(typeStaged, target+".type"); err != nil {
		return "", err
	}
	return hash, nil
}

// Open returns an open blob with its validated content type.
func (s *fileBlobs) Open(app, hash string) (Blob, error) {
	if !ValidHash(hash) {
		return nil, fmt.Errorf("invalid blob hash")
	}
	dir, err := s.blobDir(app)
	if err != nil {
		return nil, err
	}
	file, err := s.root.Open(filepath.Join(dir, hash))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fs.ErrNotExist
	}

	contentType := defaultContentType
	data, err := s.root.ReadFile(filepath.Join(dir, hash+".type"))
	if err == nil {
		contentType = normalizeContentType(string(data))
	} else if !os.IsNotExist(err) {
		_ = file.Close()
		return nil, err
	}
	return &fileBlob{File: file, contentType: contentType}, nil
}

// Delete removes a stored blob and its content-type sidecar.
func (s *fileBlobs) Delete(app, hash string) error {
	if !ValidHash(hash) {
		return fmt.Errorf("invalid blob hash")
	}
	dir, err := s.blobDir(app)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, hash)
	info, err := s.root.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fs.ErrNotExist
	}
	if err := s.root.Remove(path); err != nil {
		return err
	}
	if err := s.root.Remove(filepath.Join(dir, hash+".type")); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
