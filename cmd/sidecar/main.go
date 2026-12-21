package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"

	"github.com/Wiliyantoro/branding-go/internal/store"
)

func main() {
	db, err := store.OpenDB()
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
		posts, err := store.Posts(db, search)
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
		b, err := store.PostBySlug(db, slug)
		if err != nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(b)
	})

	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		s, err := store.SiteSettings(db)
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
	log.Println("sidecar on :" + port)
	log.Fatal(http.ListenAndServe(":"+port, mux))
}
