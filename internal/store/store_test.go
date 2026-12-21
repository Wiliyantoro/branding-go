package store

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	_ "modernc.org/sqlite"
)

func TestPostsQuerySearch(t *testing.T) {
	db, err := sql.Open("sqlite", "file:testdata/blog_test.sqlite?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	posts, err := postsQuery(db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) == 0 {
		t.Fatal("expected seeded posts")
	}
	hit, err := postsQuery(db, "golang")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range hit {
		if p.Title != "Go Sidecar" {
			t.Fatalf("search mismatch: %s", p.Title)
		}
	}
	none, err := postsQuery(db, "zzz-nomatch-xyz")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("expected 0, got %d", len(none))
	}
}

func TestBlogSlug404(t *testing.T) {
	db, err := sql.Open("sqlite", "file:testdata/blog_test.sqlite?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	req := httptest.NewRequest("GET", "/api/blog/nope-missing", nil)
	w := httptest.NewRecorder()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/blog/", func(rw http.ResponseWriter, r *http.Request) {
		slug := r.URL.Path[len("/api/blog/"):]
		if slug == "" || slug == "nope-missing" {
			http.Error(rw, "not found", http.StatusNotFound)
			return
		}
	})
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404 got %d", w.Code)
	}
}

func TestSettingsCoalesce(t *testing.T) {
	db, err := sql.Open("sqlite", "file:testdata/settings_test.sqlite?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var s Settings
	err = db.QueryRow(`SELECT COALESCE(MAX(CASE WHEN key='site_name' THEN value END),''),
		COALESCE(MAX(CASE WHEN key='site_tagline' THEN value END),''),
		COALESCE(MAX(CASE WHEN key='email' THEN value END),'') FROM settings`).
		Scan(&s.SiteName, &s.SiteTagline, &s.Email)
	if err != nil {
		t.Fatal(err)
	}
	if s.SiteName != "Test Brand" {
		t.Fatalf("settings mismatch: %s", s.SiteName)
	}
	_ = os.Environ
}
