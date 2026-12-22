package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ---------- session ----------
var adminSessions = map[string]bool{} // cookie value -> valid

func issueAdminSession(w http.ResponseWriter) {
	token := fmt.Sprintf("%x", time.Now().UnixNano())
	adminSessions[token] = true
	http.SetCookie(w, &http.Cookie{
		Name:     "pb_admin_session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   8 * 3600,
	})
}

func clearAdminSession(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "pb_admin_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
	})
}

func hasAdminSession(r *http.Request) bool {
	c, err := r.Cookie("pb_admin_session")
	if err != nil {
		return false
	}
	return adminSessions[c.Value]
}

func renderErr(w http.ResponseWriter, msg string) {
	tmpl := template.Must(template.New("err").ParseFiles("web/templates/admin/base.tmpl", "web/templates/admin/login.tmpl"))
	data := map[string]any{"Title": "Login Admin", "Page": "login", "Error": msg}
	render(w, tmpl, data)
}

// ---------- collection field config ----------
type adminField struct {
	Name string
	Label string
	Type string // text, textarea, number, bool, url, datetime, slug, hidden
}

type adminCollection struct {
	Name   string
	Label  string
	Fields []adminField
}

var adminCollections = map[string]adminCollection{
	"blog_posts": {
		Name: "blog_posts",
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
		Name: "services",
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
		Name: "testimonials",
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
		Name: "portfolios",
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
		Name: "settings",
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
		tmpl := template.Must(template.New("login").ParseFiles("web/templates/admin/login.tmpl", "web/templates/admin/base.tmpl"))
		render(w, tmpl, map[string]any{"Title": "Login Admin", "Page": "login"})
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	email := strings.TrimSpace(r.PostFormValue("email"))
	password := r.PostFormValue("password")
	if email == "" || password == "" {
		renderErr(w, "Email dan password wajib diisi")
		return
	}
	// verify via PocketBase
	token, err := pb.authTokenDirect(email, password)
	if err != nil {
		renderErr(w, "Login gagal: kredensial salah")
		return
	}
	_ = token
	issueAdminSession(w)
	http.Redirect(w, r, "/admin/", http.StatusFound)
}

func adminLogoutHandler(w http.ResponseWriter, r *http.Request) {
	clearAdminSession(w)
	http.Redirect(w, r, "/admin/login", http.StatusFound)
}

// ---------- dashboard ----------
func adminDashboardHandler(w http.ResponseWriter, r *http.Request) {
	if !hasAdminSession(r) {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return
	}
	type stat struct {
		Label string
		Value int
	}
	stats := []stat{}
	for _, coll := range []string{"blog_posts", "services", "testimonials", "portfolios", "settings"} {
		list, err := pb.listRecords(coll, url.Values{"perPage": {"1"}})
		if err != nil {
			continue
		}
		stats = append(stats, stat{Label: adminCollections[coll].Label, Value: list.TotalItems})
	}
	tmpl := template.Must(template.New("dashboard").Funcs(templateFuncs).ParseFiles("web/templates/admin/base.tmpl", "web/templates/admin/dashboard.tmpl"))
	data := map[string]any{"Title": "Dashboard", "Page": "dashboard", "Stats": stats}
	render(w, tmpl, data)
}

// ---------- generic list ----------
func adminListHandler(w http.ResponseWriter, r *http.Request) {
	if !hasAdminSession(r) {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return
	}
	collName := strings.TrimPrefix(r.URL.Path, "/admin/")
	coll, ok := getAdminCollection(collName)
	if !ok {
		http.NotFound(w, r)
		return
	}
	list, err := pb.listRecords(collName, url.Values{"perPage": {"50"}})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	type row struct {
		ID string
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
	tmpl := template.Must(template.New("list").Funcs(templateFuncs).ParseFiles("web/templates/admin/base.tmpl", "web/templates/admin/list.tmpl"))
	data := map[string]any{
		"Title": coll.Label,
		"Page": collName,
		"Collection": coll,
		"Rows": rows,
	}
	render(w, tmpl, data)
}

// ---------- generic form ----------
func adminFormHandler(w http.ResponseWriter, r *http.Request) {
	if !hasAdminSession(r) {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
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
		rec, err = pb.getRecord(collName, parts[1])
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	} else {
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodPost {
		data := map[string]interface{}{}
		for _, f := range coll.Fields {
			switch f.Type {
			case "bool":
				data[f.Name] = r.PostFormValue(f.Name) == "on"
			case "number":
				data[f.Name] = r.PostFormValue(f.Name)
			default:
				data[f.Name] = r.PostFormValue(f.Name)
			}
		}
		if parts[1] == "new" {
			if _, err := pb.createRecord(collName, data); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		} else {
			if _, err := pb.updateRecord(collName, rec.ID, data); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
		http.Redirect(w, r, "/admin/"+collName, http.StatusFound)
		return
	}
	tmpl := template.Must(template.New("form").Funcs(templateFuncs).ParseFiles("web/templates/admin/base.tmpl", "web/templates/admin/form.tmpl"))
	action := "new"
	if rec.ID != "" {
		action = "edit"
	}
	data := map[string]any{
		"Title": coll.Label + " - " + action,
		"Page": collName,
		"Collection": coll,
		"Record": rec,
		"Action": action,
	}
	render(w, tmpl, data)
}

// ---------- delete ----------
func adminDeleteHandler(w http.ResponseWriter, r *http.Request) {
	if !hasAdminSession(r) {
		http.Redirect(w, r, "/admin/login", http.StatusFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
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
	if err := pb.deleteRecord(collName, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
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

func (c *pbClient) authTokenDirect(email, password string) (string, error) {
	body := map[string]string{"identity": email, "password": password}
	buf, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", c.baseURL+"/api/collections/_superusers/auth-with-password", bytes.NewReader(buf))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("auth %d", resp.StatusCode)
	}
	var res struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}
	return res.Token, nil
}
