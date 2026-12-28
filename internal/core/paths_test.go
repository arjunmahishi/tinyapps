package core

import (
	"path/filepath"
	"reflect"
	"testing"
)

func TestParseRef(t *testing.T) {
	tests := []struct {
		raw     string
		ok      bool
		folders []string
		name    string
	}{
		{"todo", true, []string{}, "todo"},
		{"data", true, []string{}, "data"},
		{"work/todo", true, []string{"work"}, "todo"},
		{"apps/todo", false, nil, ""},
		{"work/data/todo", false, nil, ""},
		{"frame", false, nil, ""},
		{"app/frame", false, nil, ""},
		{"../todo", false, nil, ""},
		{"/todo", false, nil, ""},
		{"Todo", false, nil, ""},
		{"", false, nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			got, ok := ParseRef(tt.raw)
			if ok != tt.ok {
				t.Fatalf("ParseRef(%q) ok = %v, want %v", tt.raw, ok, tt.ok)
			}
			if !ok {
				return
			}
			if !reflect.DeepEqual(got.Folders, tt.folders) || got.Name != tt.name {
				t.Fatalf("ParseRef(%q) = %#v, want folders %v name %q", tt.raw, got, tt.folders, tt.name)
			}
		})
	}
}

func TestPaths(t *testing.T) {
	home := filepath.Join("tmp", "home")
	tests := []struct {
		name      string
		kind      string
		ref       string
		page      string
		db        string
		blob      string
		wantError bool
	}{
		{
			name: "top-level app",
			kind: KindApps,
			ref:  "todo",
			page: filepath.Join(home, "web", "apps", "todo.html"),
			db:   filepath.Join(home, "data", "todo.sqlite"),
			blob: filepath.Join(home, "data", "todo", "blobs"),
		},
		{
			name: "nested app",
			kind: KindApps,
			ref:  "work/todo",
			page: filepath.Join(home, "web", "work", "apps", "todo.html"),
			db:   filepath.Join(home, "web", "work", "data", "todo.sqlite"),
			blob: filepath.Join(home, "web", "work", "data", "todo", "blobs"),
		},
		{
			name: "nested artifact",
			kind: KindArtifacts,
			ref:  "work/report",
			page: filepath.Join(home, "web", "work", "artifacts", "report.html"),
		},
		{
			name:      "invalid kind",
			kind:      "pages",
			ref:       "todo",
			wantError: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page, err := PagePath(home, tt.kind, tt.ref)
			if tt.wantError {
				if err == nil {
					t.Fatal("PagePath succeeded, want error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if page != tt.page {
				t.Errorf("PagePath = %q, want %q", page, tt.page)
			}
			if tt.db == "" {
				return
			}
			db, err := DBPath(home, tt.ref)
			if err != nil {
				t.Fatal(err)
			}
			if db != tt.db {
				t.Errorf("DBPath = %q, want %q", db, tt.db)
			}
			blob, err := BlobDir(home, tt.ref)
			if err != nil {
				t.Fatal(err)
			}
			if blob != tt.blob {
				t.Errorf("BlobDir = %q, want %q", blob, tt.blob)
			}
		})
	}
}
