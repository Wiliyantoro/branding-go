package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"

	_ "modernc.org/sqlite"
)

type BlogPost struct {
	ID            int64  `json:"id"`
	Title         string `json:"title"`
	Slug          string `json:"slug"`
	Excerpt       string `json:"excerpt"`
	Category      string `json:"category"`
	FeaturedImage string `json:"featured_image"`
	PublishedAt   string `json:"published_at"`
	ViewsCount    int    `json:"views_count"`
	Content       string `json:"content,omitempty"`
	SafeHTML      string `json:"safe_content_html,omitempty"`
}

type Settings struct {
	SiteName    string `json:"site_name"`
	SiteTagline string `json:"site_tagline"`
	Email       string `json:"email"`
}

func openDB() (*sql.DB, error) {
	path := os.Getenv("BRANDING_DB")
	if path == "" {
		path = "/var/www/branding/database/database.sqlite"
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func postsQuery(db *sql.DB, search string) ([]BlogPost, error) {
	q := `SELECT id,title,slug,COALESCE(excerpt,''),category,COALESCE(featured_image,''),published_at,views_count
	      FROM blog_posts WHERE is_published=1`
	args := []any{}
	if search != "" {
		q += ` AND (title LIKE ? OR excerpt LIKE ? OR category LIKE ?)`
		p := "%" + search + "%"
		args = append(args, p, p, p)
	}
	q += ` ORDER BY published_at DESC LIMIT 50`
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BlogPost{}
	for rows.Next() {
		var b BlogPost
		if err := rows.Scan(&b.ID, &b.Title, &b.Slug, &b.Excerpt, &b.Category, &b.FeaturedImage, &b.PublishedAt, &b.ViewsCount); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func main() {
	db, err := openDB()
	if err != nil {
		log.Fatal("db: ", err)
	}
	mux := http.NewServeMux()

	mux.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"status":"ok"}`))
	})

	mux.HandleFunc("/api/blog", func(w http.ResponseWriter, r *http.Request) {
		search := strings.TrimSpace(r.URL.Query().Get("search"))
		posts, err := postsQuery(db, search)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"data": posts, "count": len(posts)})
	})

	mux.HandleFunc("/api/blog/", func(w http.ResponseWriter, r *http.Request) {
		slug := strings.TrimPrefix(r.URL.Path, "/api/blog/")
		if slug == "" || strings.Contains(slug, "/") {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		var b BlogPost
		err := db.QueryRow(`SELECT id,title,slug,COALESCE(excerpt,''),category,COALESCE(featured_image,''),published_at,views_count,COALESCE(safe_content_html,''),COALESCE(content,'')
			FROM blog_posts WHERE slug=? AND is_published=1`, slug).
			Scan(&b.ID, &b.Title, &b.Slug, &b.Excerpt, &b.Category, &b.FeaturedImage, &b.PublishedAt, &b.ViewsCount, &b.SafeHTML, &b.Content)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(b)
	})

	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		var s Settings
		err := db.QueryRow(`SELECT COALESCE(MAX(CASE WHEN key='site_name' THEN value END),''),
			COALESCE(MAX(CASE WHEN key='site_tagline' THEN value END),''),
			COALESCE(MAX(CASE WHEN key='email' THEN value END),'') FROM settings`).
			Scan(&s.SiteName, &s.SiteTagline, &s.Email)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s)
	})

	port := os.Getenv("BRANDING_PORT")
	if port == "" {
		port = "8081"
	}
	fmt.Println("sidecar on :" + port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}
