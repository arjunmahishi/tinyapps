package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/arjunmahishi/tinyapps/internal/core"
)

const (
	artifactCSP = "sandbox allow-scripts allow-downloads; form-action 'none'"
	hostCSP     = "frame-ancestors 'none'"
	sandboxBase = "allow-scripts allow-downloads"
	popupExtra  = " allow-popups allow-popups-to-escape-sandbox"
	popupMarker = `<meta name="tinyapps-permissions" content="allow-popups">`
	blobCSP     = "sandbox"
)

var (
	headTag = regexp.MustCompile(`(?is)<head\b[^>]*>`)
	doctype = regexp.MustCompile(`(?is)<!doctype[^>]*>`)
)

func (s *Server) serveApp(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	if app, hash, ok := splitBlobPath(ref); ok {
		s.serveBlob(w, r, app, hash)
		return
	}
	if app, ok := strings.CutSuffix(ref, "/frame"); ok {
		s.serveFrame(w, app)
		return
	}
	s.serveHost(w, ref)
}

func (s *Server) pagePath(kind, ref string) (string, error) {
	if _, ok := core.ParseRef(ref); !ok {
		return "", fmt.Errorf("invalid ref: %s", ref)
	}
	page, err := core.PagePath(s.home, kind, ref)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(filepath.Join(s.home, "web"), page)
	if err != nil {
		return "", err
	}
	info, err := s.web.Stat(rel)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("page not found: %s", ref)
	}
	return filepath.ToSlash(rel), nil
}

func (s *Server) readPage(kind, ref string) ([]byte, error) {
	rel, err := s.pagePath(kind, ref)
	if err != nil {
		return nil, err
	}
	file, err := s.web.Open(rel)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func (s *Server) serveBlob(w http.ResponseWriter, r *http.Request, app, hash string) {
	if _, err := s.pagePath(core.KindApps, app); err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	blob, err := s.blobs.Open(app, hash)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.writeJSON(w, http.StatusNotFound, "not found")
			return
		}
		log.Printf("open blob for %s: %v", app, err)
		s.writeJSON(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer blob.Close()
	header := w.Header()
	header.Set("Content-Type", blob.ContentType())
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Content-Security-Policy", blobCSP)
	http.ServeContent(w, r, "", time.Time{}, blob)
}

func (s *Server) serveArtifact(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	data, err := s.readPage(core.KindArtifacts, ref)
	if err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	writePage(w, http.StatusOK, data, artifactCSP)
}

func (s *Server) serveHost(w http.ResponseWriter, ref string) {
	page, err := s.readPage(core.KindApps, ref)
	if err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	sandbox := sandboxFor(page)
	var out bytes.Buffer
	err = s.host.Execute(&out, struct {
		Ref     string
		API     string
		Sandbox string
	}{Ref: ref, API: s.basePath + "/api/apps/" + ref, Sandbox: sandbox})
	if err != nil {
		s.writeServerError(w, err)
		return
	}
	writePage(w, http.StatusOK, out.Bytes(), hostCSP)
}

func (s *Server) serveFrame(w http.ResponseWriter, ref string) {
	page, err := s.readPage(core.KindApps, ref)
	if err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	var sdk bytes.Buffer
	if err := s.sdk.Execute(&sdk, struct{ Name string }{Name: ref}); err != nil {
		s.writeServerError(w, err)
		return
	}
	csp := "sandbox " + sandboxFor(page) + "; connect-src 'none'; form-action 'none'"
	writePage(w, http.StatusOK, []byte(inject(string(page), sdk.String())), csp)
}

func sandboxFor(page []byte) string {
	if bytes.Contains(page, []byte(popupMarker)) {
		return sandboxBase + popupExtra
	}
	return sandboxBase
}

func inject(page, script string) string {
	for _, pattern := range []*regexp.Regexp{headTag, doctype} {
		if loc := pattern.FindStringIndex(page); loc != nil {
			return page[:loc[1]] + script + page[loc[1]:]
		}
	}
	return script + page
}
