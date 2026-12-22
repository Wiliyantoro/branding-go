package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- session ----------

const (
	adminSessionCookie = "pb_admin_session"
	adminSessionTTL    = 8 * time.Hour
)

type adminSession struct {
	UserID    string
	Email     string
	PBToken   string
	CSRFToken string
	ExpiresAt time.Time
}

var (
	adminSessions   = map[string]adminSession{}
	adminSessionsMu sync.Mutex
)

func randomAdminToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return strings.Contains(r.Header.Get("CF-Visitor"), `"scheme":"https"`)
}

func issueAdminSession(w http.ResponseWriter, r *http.Request, auth *pbAuthResult) error {
	token, err := randomAdminToken()
	if err != nil {
		return err
	}
	csrf, err := randomAdminToken()
	if err != nil {
		return err
	}
	adminSessionsMu.Lock()
	adminSessions[token] = adminSession{
		UserID:    auth.Record.ID,
		Email:     auth.Record.String("email"),
		PBToken:   auth.Token,
		CSRFToken: csrf,
		ExpiresAt: time.Now().Add(adminSessionTTL),
	}
	adminSessionsMu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     adminSessionCookie,
		Value:    token,
		Path:     "/admin",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(adminSessionTTL.Seconds()),
	})
	return nil
}

func currentAdminSession(r *http.Request) (string, adminSession, bool) {
	c, err := r.Cookie(adminSessionCookie)
	if err != nil || c.Value == "" {
		return "", adminSession{}, false
	}
	adminSessionsMu.Lock()
	defer adminSessionsMu.Unlock()
	sess, ok := adminSessions[c.Value]
	if !ok {
		return "", adminSession{}, false
	}
	if time.Now().After(sess.ExpiresAt) {
		delete(adminSessions, c.Value)
		return "", adminSession{}, false
	}
	return c.Value, sess, true
}

func hasAdminSession(r *http.Request) bool {
	_, _, ok := currentAdminSession(r)
	return ok
}

func requireAdminSession(w http.ResponseWriter, r *http.Request) (string, adminSession, bool) {
	token, sess, ok := currentAdminSession(r)
	if !ok {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return "", adminSession{}, false
	}
	return token, sess, true
}

func updateAdminSession(token string, mutate func(*adminSession)) bool {
	adminSessionsMu.Lock()
	defer adminSessionsMu.Unlock()
	sess, ok := adminSessions[token]
	if !ok {
		return false
	}
	mutate(&sess)
	adminSessions[token] = sess
	return true
}

func invalidateAdminSessionsForUser(userID, exceptToken string) {
	adminSessionsMu.Lock()
	defer adminSessionsMu.Unlock()
	for token, sess := range adminSessions {
		if sess.UserID == userID && token != exceptToken {
			delete(adminSessions, token)
		}
	}
}

func clearAdminSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(adminSessionCookie); err == nil {
		adminSessionsMu.Lock()
		delete(adminSessions, c.Value)
		adminSessionsMu.Unlock()
	}
	// Clear both the current /admin cookie and the legacy / cookie.
	for _, path := range []string{"/admin", "/"} {
		http.SetCookie(w, &http.Cookie{
			Name:     adminSessionCookie,
			Value:    "",
			Path:     path,
			HttpOnly: true,
			Secure:   isHTTPSRequest(r),
			SameSite: http.SameSiteLaxMode,
			MaxAge:   -1,
		})
	}
}

func validAdminCSRF(sess adminSession, r *http.Request) bool {
	got := r.PostFormValue("csrf_token")
	if got == "" || sess.CSRFToken == "" || len(got) != len(sess.CSRFToken) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRFToken)) == 1
}

// ---------- templates ----------

func adminTemplatePath(name string) string {
	candidates := []string{
		filepath.Join("web", "templates", "admin", name),
		filepath.Join("..", "..", "web", "templates", "admin", name),
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return candidates[0]
}

func adminTemplate(name string) *template.Template {
	return template.Must(template.New(name).Funcs(templateFuncs).ParseFiles(
		adminTemplatePath("base.tmpl"),
		adminTemplatePath(name),
	))
}

func renderAdmin(w http.ResponseWriter, tmpl *template.Template, data any, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if status != 0 && status != http.StatusOK {
		w.WriteHeader(status)
	}
	if err := tmpl.ExecuteTemplate(w, "base", data); err != nil {
		log.Println("render admin:", err)
	}
}

func renderErr(w http.ResponseWriter, msg string) {
	data := map[string]any{"Title": "Login Admin", "Page": "login", "Error": msg}
	renderAdmin(w, adminTemplate("login.tmpl"), data, http.StatusUnauthorized)
}

// ---------- login rate limit ----------

type loginAttempt struct {
	Count       int
	WindowStart time.Time
	LockedUntil time.Time
}

var (
	loginAttempts   = map[string]*loginAttempt{}
	loginAttemptsMu sync.Mutex
)

func adminClientIP(r *http.Request) string {
	for _, header := range []string{"CF-Connecting-IP", "X-Real-IP"} {
		if ip := net.ParseIP(strings.TrimSpace(r.Header.Get(header))); ip != nil {
			return ip.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}

func loginAttemptKey(r *http.Request, email string) string {
	return adminClientIP(r) + "|" + strings.ToLower(strings.TrimSpace(email))
}

func loginAllowed(key string) bool {
	now := time.Now()
	loginAttemptsMu.Lock()
	defer loginAttemptsMu.Unlock()
	attempt := loginAttempts[key]
	if attempt == nil {
		return true
	}
	if now.Before(attempt.LockedUntil) {
		return false
	}
	if now.Sub(attempt.WindowStart) > 15*time.Minute {
		delete(loginAttempts, key)
	}
	return true
}

func recordLoginFailure(key string) {
	now := time.Now()
	loginAttemptsMu.Lock()
	defer loginAttemptsMu.Unlock()
	if len(loginAttempts) > 1000 {
		for k, attempt := range loginAttempts {
			if now.Sub(attempt.WindowStart) > 15*time.Minute && now.After(attempt.LockedUntil) {
				delete(loginAttempts, k)
			}
		}
	}
	attempt := loginAttempts[key]
	if attempt == nil || now.Sub(attempt.WindowStart) > 15*time.Minute {
		attempt = &loginAttempt{WindowStart: now}
		loginAttempts[key] = attempt
	}
	attempt.Count++
	if attempt.Count >= 10 {
		attempt.LockedUntil = now.Add(15 * time.Minute)
	}
}

func clearLoginFailures(key string) {
	loginAttemptsMu.Lock()
	delete(loginAttempts, key)
	loginAttemptsMu.Unlock()
}

// ---------- collection field config ----------
type adminField struct {
	Name  string
	Label string
	Type  string // text, textarea, number, bool, url, datetime, slug, hidden
}

type adminCollection struct {
	Name   string
	Label  string
	Fields []adminField
}

var adminCollections = map[string]adminCollection{
	"blog_posts": {
		Name:  "blog_posts",
		Label: "Blog Posts",
		Fields: []adminField{
			{Name: "title", Label: "Judul", Type: "text"},
			{Name: "slug", Label: "Slug", Type: "slug"},
			{Name: "excerpt", Label: "Ringkasan", Type: "textarea"},
			{Name: "content", Label: "Konten (HTML)", Type: "textarea"},
			{Name: "category", Label: "Kategori", Type: "text"},
			{Name: "featured_image", Label: "Gambar", Type: "url"},
			{Name: "is_published", Label: "Publish", Type: "bool"},
			{Name: "published_at", Label: "Tanggal Publikasi", Type: "datetime"},
			{Name: "views_count", Label: "Views", Type: "number"},
		},
	},
	"services": {
		Name:  "services",
		Label: "Services",
		Fields: []adminField{
			{Name: "icon", Label: "Icon class", Type: "text"},
			{Name: "title", Label: "Judul", Type: "text"},
			{Name: "description", Label: "Deskripsi", Type: "textarea"},
			{Name: "price", Label: "Harga", Type: "number"},
			{Name: "price_label", Label: "Label harga", Type: "text"},
			{Name: "is_published", Label: "Publish", Type: "bool"},
			{Name: "sort_order", Label: "Urutan", Type: "number"},
		},
	},
	"testimonials": {
		Name:  "testimonials",
		Label: "Testimonials",
		Fields: []adminField{
			{Name: "client_name", Label: "Nama klien", Type: "text"},
			{Name: "client_title", Label: "Jabatan", Type: "text"},
			{Name: "client_company", Label: "Perusahaan", Type: "text"},
			{Name: "client_avatar", Label: "Avatar URL", Type: "url"},
			{Name: "content", Label: "Testimoni", Type: "textarea"},
			{Name: "rating", Label: "Rating", Type: "number"},
			{Name: "is_published", Label: "Publish", Type: "bool"},
			{Name: "sort_order", Label: "Urutan", Type: "number"},
		},
	},
	"portfolios": {
		Name:  "portfolios",
		Label: "Portfolios",
		Fields: []adminField{
			{Name: "title", Label: "Judul", Type: "text"},
			{Name: "description", Label: "Deskripsi", Type: "textarea"},
			{Name: "image", Label: "Gambar", Type: "url"},
			{Name: "url", Label: "URL proyek", Type: "url"},
			{Name: "category", Label: "Kategori", Type: "text"},
			{Name: "tech_stack", Label: "Tech stack", Type: "text"},
			{Name: "is_featured", Label: "Featured", Type: "bool"},
			{Name: "sort_order", Label: "Urutan", Type: "number"},
			{Name: "is_published", Label: "Publish", Type: "bool"},
		},
	},
	"settings": {
		Name:  "settings",
		Label: "Settings",
		Fields: []adminField{
			{Name: "group", Label: "Group", Type: "text"},
			{Name: "key", Label: "Key", Type: "text"},
			{Name: "value", Label: "Nilai", Type: "textarea"},
		},
	},
}

func getAdminCollection(name string) (adminCollection, bool) {
	c, ok := adminCollections[name]
	return c, ok
}

// ---------- auth handlers ----------
func adminLoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		if hasAdminSession(r) {
			http.Redirect(w, r, "/admin/", http.StatusFound)
			return
		}
		renderAdmin(w, adminTemplate("login.tmpl"), map[string]any{"Title": "Login Admin", "Page": "login"}, http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	password := r.PostFormValue("password")
	if email == "" || password == "" {
		renderErr(w, "Email dan password wajib diisi")
		return
	}
	key := loginAttemptKey(r, email)
	if !loginAllowed(key) {
		renderErr(w, "Terlalu banyak percobaan login. Coba lagi dalam 15 menit.")
		return
	}
	auth, err := pb.authWithPassword(email, password)
	if err != nil {
		recordLoginFailure(key)
		renderErr(w, "Login gagal: kredensial salah")
		return
	}
	clearLoginFailures(key)
	if err := issueAdminSession(w, r, auth); err != nil {
		http.Error(w, "gagal membuat sesi", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

func adminLogoutHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		if hasAdminSession(r) {
			http.Redirect(w, r, "/admin/", http.StatusFound)
		} else {
			http.Redirect(w, r, "/admin/login", http.StatusFound)
		}
		return
	}
	if _, sess, ok := currentAdminSession(r); ok && !validAdminCSRF(sess, r) {
		http.Error(w, "token keamanan tidak valid", http.StatusForbidden)
		return
	}
	clearAdminSession(w, r)
	http.Redirect(w, r, "/admin/login", http.StatusFound)
}

// ---------- dashboard ----------
func adminDashboardHandler(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	type stat struct {
		Label string
		Value int
	}
	stats := []stat{}
	for _, coll := range []string{"blog_posts", "services", "testimonials", "portfolios", "settings"} {
		list, err := pb.listRecords(sess.PBToken, coll, url.Values{"perPage": {"1"}})
		if err != nil {
			continue
		}
		stats = append(stats, stat{Label: adminCollections[coll].Label, Value: list.TotalItems})
	}
	if list, err := pb.listRecords(sess.PBToken, superusersCollection, url.Values{"perPage": {"1"}}); err == nil {
		stats = append(stats, stat{Label: "Users", Value: list.TotalItems})
	}
	if list, err := pb.listRecords(sess.PBToken, agentAPIKeysCollection, url.Values{"perPage": {"1"}}); err == nil {
		stats = append(stats, stat{Label: "API Keys", Value: list.TotalItems})
	}
	data := map[string]any{
		"Title":       "Dashboard",
		"Page":        "dashboard",
		"Stats":       stats,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
	}
	renderAdmin(w, adminTemplate("dashboard.tmpl"), data, http.StatusOK)
}

// ---------- generic list ----------
func adminListHandler(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	collName := strings.TrimPrefix(r.URL.Path, "/admin/")
	coll, ok := getAdminCollection(collName)
	if !ok {
		http.NotFound(w, r)
		return
	}
	list, err := pb.listRecords(sess.PBToken, collName, url.Values{"perPage": {"50"}})
	if err != nil {
		http.Error(w, "gagal memuat data", http.StatusInternalServerError)
		return
	}
	type row struct {
		ID     string
		Values map[string]string
	}
	rows := []row{}
	for _, it := range list.Items {
		vals := map[string]string{}
		for _, f := range coll.Fields {
			vals[f.Name] = fmt.Sprintf("%v", it.field(f.Name))
		}
		rows = append(rows, row{ID: it.ID, Values: vals})
	}
	data := map[string]any{
		"Title":       coll.Label,
		"Page":        collName,
		"Collection":  coll,
		"Rows":        rows,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
	}
	renderAdmin(w, adminTemplate("list.tmpl"), data, http.StatusOK)
}

// ---------- generic form ----------
func adminFormHandler(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/admin/")
	parts := strings.Split(path, "/")
	collName := parts[0]
	coll, ok := getAdminCollection(collName)
	if !ok {
		http.NotFound(w, r)
		return
	}
	var rec *PBRecord
	var err error
	if len(parts) > 1 && parts[1] == "new" {
		rec = &PBRecord{Data: map[string]interface{}{}}
	} else if len(parts) > 1 {
		rec, err = pb.getRecord(sess.PBToken, collName, parts[1])
		if err != nil {
			http.Error(w, "data tidak ditemukan", http.StatusNotFound)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost {
		if !validAdminCSRF(sess, r) {
			http.Error(w, "token keamanan tidak valid", http.StatusForbidden)
			return
		}
		data := map[string]interface{}{}
		for _, f := range coll.Fields {
			switch f.Type {
			case "bool":
				data[f.Name] = r.PostFormValue(f.Name) == "on"
			default:
				data[f.Name] = r.PostFormValue(f.Name)
			}
		}
		if parts[1] == "new" {
			if _, err := pb.createRecord(sess.PBToken, collName, data); err != nil {
				http.Error(w, "gagal menyimpan data", http.StatusInternalServerError)
				return
			}
		} else {
			if _, err := pb.updateRecord(sess.PBToken, collName, rec.ID, data); err != nil {
				http.Error(w, "gagal menyimpan data", http.StatusInternalServerError)
				return
			}
		}
		http.Redirect(w, r, "/admin/"+collName, http.StatusFound)
		return
	}
	action := "new"
	if rec.ID != "" {
		action = "edit"
	}
	data := map[string]any{
		"Title":       coll.Label + " - " + action,
		"Page":        collName,
		"Collection":  coll,
		"Record":      rec,
		"Action":      action,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
	}
	renderAdmin(w, adminTemplate("form.tmpl"), data, http.StatusOK)
}

// ---------- delete ----------
func adminDeleteHandler(w http.ResponseWriter, r *http.Request) {
	_, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !validAdminCSRF(sess, r) {
		http.Error(w, "token keamanan tidak valid", http.StatusForbidden)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/admin/")
	parts := strings.Split(path, "/")
	if len(parts) != 3 || parts[2] != "delete" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	collName := parts[0]
	id := parts[1]
	if _, ok := getAdminCollection(collName); !ok {
		http.NotFound(w, r)
		return
	}
	if err := pb.deleteRecord(sess.PBToken, collName, id); err != nil {
		http.Error(w, "gagal menghapus data", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/admin/"+collName, http.StatusFound)
}

func adminRouter(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/admin/")
	if path == "" || path == "/" {
		adminDashboardHandler(w, r)
		return
	}
	parts := strings.Split(path, "/")
	collName := parts[0]
	if collName == "users" {
		adminUsersRouter(w, r, parts)
		return
	}
	if collName == "api_keys" {
		adminAPIKeysRouter(w, r, parts)
		return
	}
	if _, ok := getAdminCollection(collName); !ok {
		http.NotFound(w, r)
		return
	}
	if len(parts) == 1 {
		adminListHandler(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "new" {
		adminFormHandler(w, r)
		return
	}
	if len(parts) == 3 && parts[2] == "edit" {
		adminFormHandler(w, r)
		return
	}
	if len(parts) == 3 && parts[2] == "delete" && r.Method == http.MethodPost {
		adminDeleteHandler(w, r)
		return
	}
	http.NotFound(w, r)
}
