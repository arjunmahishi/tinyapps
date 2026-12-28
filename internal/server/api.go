package server

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"math"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/arjunmahishi/tinyapps/internal/core"
	"github.com/arjunmahishi/tinyapps/internal/core/blobs"
	"github.com/arjunmahishi/tinyapps/internal/core/db"
)

const maxRequestBody = 1_000_000

func (s *Server) serveAPI(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("ref")
	if app, ok := strings.CutSuffix(ref, "/sql"); ok {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.writeJSON(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.serveSQL(w, r, app)
		return
	}
	if app, ok := strings.CutSuffix(ref, "/blobs"); ok {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			s.writeJSON(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.serveBlobUpload(w, r, app)
		return
	}
	if app, hash, ok := splitBlobPath(ref); ok {
		if r.Method != http.MethodDelete {
			w.Header().Set("Allow", http.MethodDelete)
			s.writeJSON(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		s.serveBlobDelete(w, r, app, hash)
		return
	}
	s.writeJSON(w, http.StatusNotFound, "not found")
}

func splitBlobPath(ref string) (app, hash string, ok bool) {
	const marker = "/blobs/"
	index := strings.LastIndex(ref, marker)
	if index <= 0 {
		return "", "", false
	}
	app = ref[:index]
	hash = ref[index+len(marker):]
	if !blobs.ValidHash(hash) {
		return "", "", false
	}
	return app, hash, true
}

func (s *Server) serveBlobUpload(w http.ResponseWriter, r *http.Request, app string) {
	if _, err := s.pagePath(core.KindApps, app); err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	if !sameOrigin(r) {
		s.writeJSON(w, http.StatusForbidden, "forbidden origin")
		return
	}
	hash, err := s.blobs.Put(app, r.Body, r.Header.Get("Content-Type"))
	if err != nil {
		log.Printf("store blob for %s: %v", app, err)
		s.writeJSON(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.writeJSONValue(w, http.StatusOK, map[string]string{"hash": hash})
}

func (s *Server) serveBlobDelete(w http.ResponseWriter, r *http.Request, app, hash string) {
	if _, err := s.pagePath(core.KindApps, app); err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	if !sameOrigin(r) {
		s.writeJSON(w, http.StatusForbidden, "forbidden origin")
		return
	}
	if err := s.blobs.Delete(app, hash); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.writeJSON(w, http.StatusNotFound, "not found")
			return
		}
		log.Printf("delete blob for %s: %v", app, err)
		s.writeJSON(w, http.StatusInternalServerError, "internal error")
		return
	}
	s.writeJSONValue(w, http.StatusOK, map[string]string{"hash": hash})
}

func (s *Server) serveSQL(w http.ResponseWriter, r *http.Request, app string) {
	if _, err := s.pagePath(core.KindApps, app); err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	if !sameOrigin(r) {
		s.writeJSON(w, http.StatusForbidden, "forbidden origin")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		s.writeJSON(w, http.StatusUnsupportedMediaType, "expected application/json")
		return
	}
	if r.ContentLength > maxRequestBody {
		s.writeJSON(w, http.StatusRequestEntityTooLarge, "request too large")
		return
	}
	sqlText, args, err := decodeSQLRequest(w, r)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, "request too large")
			return
		}
		s.writeJSON(w, http.StatusBadRequest, "bad request: "+err.Error())
		return
	}

	path, err := core.DBPath(s.home, app)
	if err != nil {
		s.writeJSON(w, http.StatusNotFound, "not found")
		return
	}
	database, err := db.Open(path)
	if err != nil {
		log.Printf("open database for %s: %v", app, err)
		s.writeJSON(w, http.StatusInternalServerError, "internal error")
		return
	}
	rows, err := db.Query(r.Context(), database, sqlText, args...)
	if err != nil {
		_ = database.Close()
		s.writeJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	result, err := readRows(rows)
	_ = rows.Close()
	_ = database.Close()
	if err != nil {
		var encodeErr resultEncodingError
		if errors.As(err, &encodeErr) {
			log.Printf("encode SQL result for %s: %v", app, err)
			s.writeJSON(w, http.StatusInternalServerError, "internal error")
			return
		}
		s.writeJSON(w, http.StatusBadRequest, err.Error())
		return
	}
	s.writeJSONValue(w, http.StatusOK, map[string]any{"rows": result})
}

func sameOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) != 1 {
		return false
	}
	origin, err := url.Parse(origins[0])
	if err != nil || origin.User != nil || origin.Host == "" || origin.Path != "" ||
		origin.RawPath != "" || origin.RawQuery != "" || origin.ForceQuery ||
		origin.Fragment != "" || origin.RawFragment != "" || origin.Opaque != "" {
		return false
	}
	if !strings.EqualFold(origin.Scheme, "http") && !strings.EqualFold(origin.Scheme, "https") {
		return false
	}
	host, err := url.Parse("//" + r.Host)
	if err != nil || host.Hostname() == "" {
		return false
	}
	return strings.EqualFold(origin.Hostname(), host.Hostname()) && origin.Port() == host.Port()
}

func decodeSQLRequest(w http.ResponseWriter, r *http.Request) (string, []any, error) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	decoder.UseNumber()
	var payload struct {
		SQL    json.RawMessage `json:"sql"`
		Params json.RawMessage `json:"params"`
	}
	if err := decoder.Decode(&payload); err != nil {
		return "", nil, err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return "", nil, errors.New("unexpected data after request body")
		}
		return "", nil, err
	}

	sqlText, err := jsonString(payload.SQL)
	if err != nil {
		return "", nil, errors.New("sql must be a string")
	}
	args, err := decodeSQLParams(payload.Params)
	if err != nil {
		return "", nil, err
	}
	return sqlText, args, nil
}

func jsonString(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", errors.New("expected a JSON string")
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", err
	}
	return value, nil
}

func decodeSQLParams(raw json.RawMessage) ([]any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("params must be a list or object")
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("params must be a list or object")
	}
	switch params := value.(type) {
	case []any:
		args := make([]any, len(params))
		for i, param := range params {
			arg, err := sqlParam(param)
			if err != nil {
				return nil, err
			}
			args[i] = arg
		}
		return args, nil
	case map[string]any:
		args := make([]any, 0, len(params))
		for name, param := range params {
			arg, err := sqlParam(param)
			if err != nil {
				return nil, err
			}
			args = append(args, sql.Named(name, arg))
		}
		return args, nil
	default:
		return nil, errors.New("params must be a list or object")
	}
}

func sqlParam(value any) (any, error) {
	switch v := value.(type) {
	case nil, string, bool:
		return v, nil
	case json.Number:
		text := string(v)
		if !strings.ContainsAny(text, ".eE") {
			n, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				return nil, errors.New("integer parameter out of range")
			}
			return n, nil
		}
		n, err := strconv.ParseFloat(text, 64)
		if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
			return nil, errors.New("numeric parameter out of range")
		}
		return n, nil
	default:
		return nil, errors.New("params must contain only scalar values")
	}
}

type resultEncodingError struct {
	err error
}

func (e resultEncodingError) Error() string {
	return e.err.Error()
}

func readRows(rows *sql.Rows) ([]map[string]any, error) {
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, 0)
	for rows.Next() {
		values := make([]any, len(columns))
		destinations := make([]any, len(columns))
		for i := range values {
			destinations[i] = &values[i]
		}
		if err := rows.Scan(destinations...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(columns))
		for i, column := range columns {
			encoded, err := encodeValue(values[i])
			if err != nil {
				return nil, resultEncodingError{err: err}
			}
			row[column] = encoded
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func encodeValue(value any) (any, error) {
	switch v := value.(type) {
	case nil, int64, float64, string, bool:
		return v, nil
	case []byte:
		return hex.EncodeToString(v), nil
	default:
		return nil, fmt.Errorf("unsupported SQL result type %T", value)
	}
}
