// Package server provides tinyapps HTTP routing and page serving.
package server

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arjunmahishi/tinyapps/internal/core/blobs"
)

//go:embed templates/*.html
var templateFiles embed.FS

//go:embed templates/favicon.svg
var brandIcon []byte

// Server serves the tinyapps library, artifact pages, and app host/frame pages.
type Server struct {
	home       string
	basePath   string
	hosts      map[string]struct{}
	web        *os.Root
	blobs      blobs.Store
	closeBlobs func() error
	library    *template.Template
	host       *template.Template
	sdk        *template.Template
	mux        *http.ServeMux
}

// New creates the tinyapps web server at a validated base path.
func New(home string, hosts []string, basePath string) (*Server, error) {
	web, err := os.OpenRoot(filepath.Join(home, "web"))
	if err != nil {
		return nil, fmt.Errorf("open web root: %w", err)
	}
	allowed := map[string]struct{}{"localhost": {}}
	for _, host := range hosts {
		allowed[strings.ToLower(host)] = struct{}{}
	}
	blobStore, closeBlobs, err := blobs.NewFileStore(home)
	if err != nil {
		web.Close()
		return nil, fmt.Errorf("open blob root: %w", err)
	}
	templates, err := template.New("").Funcs(template.FuncMap{
		"basePath": func() string { return basePath },
	}).ParseFS(templateFiles, "templates/*.html")
	if err != nil {
		_ = closeBlobs()
		web.Close()
		return nil, fmt.Errorf("parse templates: %w", err)
	}
	s := &Server{
		home:       home,
		basePath:   basePath,
		hosts:      allowed,
		web:        web,
		blobs:      blobStore,
		closeBlobs: closeBlobs,
		library:    templates.Lookup("library.html"),
		host:       templates.Lookup("app-host.html"),
		sdk:        templates.Lookup("app-sdk.html"),
		mux:        http.NewServeMux(),
	}
	s.mux.HandleFunc("GET "+basePath+"/{$}", s.serveLibrary)
	s.mux.HandleFunc("GET "+basePath+"/favicon.svg", serveBrandIcon)
	s.mux.HandleFunc("GET "+basePath+"/apps", s.serveLibrary)
	s.mux.HandleFunc("GET "+basePath+"/artifacts", s.serveLibrary)
	s.mux.HandleFunc("GET "+basePath+"/artifacts/{ref...}", s.serveArtifact)
	s.mux.HandleFunc("GET "+basePath+"/apps/{ref...}", s.serveApp)
	s.mux.HandleFunc(basePath+"/api/apps/{ref...}", s.serveAPI)
	return s, nil
}

// Close releases resources owned by the server.
func (s *Server) Close() error {
	return errors.Join(s.web.Close(), s.closeBlobs())
}

// ServeHTTP validates the Host header and dispatches page routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.hostAllowed(r.Host) {
		s.writeJSON(w, http.StatusForbidden, "unknown host")
		return
	}
	if strings.Contains(r.URL.EscapedPath(), "%") {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) hostAllowed(host string) bool {
	if host == "" || strings.ContainsAny(host, "/ \t\r\n@") {
		return false
	}
	parsed, err := url.Parse("//" + host)
	if err != nil || parsed.Host != host || parsed.User != nil || parsed.Path != "" {
		return false
	}
	name := parsed.Hostname()
	if name == "" {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return true
	}
	_, ok := s.hosts[strings.ToLower(name)]
	return ok
}

func serveBrandIcon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "favicon.svg", time.Time{}, bytes.NewReader(brandIcon))
}

func writePage(w http.ResponseWriter, status int, body []byte, csp string) {
	header := w.Header()
	header.Set("Content-Type", "text/html; charset=utf-8")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	if csp != "" {
		header.Set("Content-Security-Policy", csp)
	}
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, message string) {
	s.writeJSONValue(w, status, map[string]string{"error": message})
}

func (s *Server) writeJSONValue(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		s.writeServerError(w, err)
		return
	}
	header := w.Header()
	header.Set("Content-Type", "application/json")
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

func (s *Server) writeServerError(w http.ResponseWriter, err error) {
	log.Printf("render error: %v", err)
	s.writeJSON(w, http.StatusInternalServerError, "internal error")
}
