package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeAgentRecord struct {
	ID       string
	Email    string
	Password string
	Name     string
	Scopes   string
	Expires  string
	Revoked  bool
}

type fakeAgentPocketBase struct {
	mu     sync.Mutex
	agents map[string]*fakeAgentRecord
	posts  map[string]map[string]any
	nextID int
}

func newFakeAgentPocketBase() *fakeAgentPocketBase {
	return &fakeAgentPocketBase{
		agents: map[string]*fakeAgentRecord{},
		posts:  map[string]map[string]any{},
		nextID: 1,
	}
}

func (f *fakeAgentPocketBase) agentJSON(agent *fakeAgentRecord) map[string]any {
	return map[string]any{
		"id": agent.ID, "collectionId": "agentkeys", "collectionName": "agent_api_keys",
		"email": agent.Email, "name": agent.Name, "scopes": agent.Scopes,
		"expires_at": agent.Expires, "last_used_at": "", "revoked": agent.Revoked,
		"created_by": "admin@branding.local", "verified": true,
		"created": "2026-12-22 04:00:00.000Z", "updated": "2026-12-22 04:00:00.000Z",
	}
}

func (f *fakeAgentPocketBase) authorizedAgent(r *http.Request) *fakeAgentRecord {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "token-superuser" {
		return &fakeAgentRecord{ID: "superuser", Email: "admin@branding.local", Name: "Owner"}
	}
	if !strings.HasPrefix(token, "token-") {
		return nil
	}
	return f.agents[strings.TrimPrefix(token, "token-")]
}

func (f *fakeAgentPocketBase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	if strings.HasSuffix(r.URL.Path, "/auth-with-password") && r.Method == http.MethodPost {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.Contains(r.URL.Path, "/_superusers/") {
			if body["identity"] == "admin@branding.local" && body["password"] == "current-password-123" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token": "token-superuser",
					"record": map[string]any{
						"id": "superuser", "collectionName": "_superusers", "email": "admin@branding.local", "verified": true,
					},
				})
				return
			}
		}
		if strings.Contains(r.URL.Path, "/agent_api_keys/") {
			for _, agent := range f.agents {
				if agent.Email == body["identity"] && agent.Password == body["password"] && !agent.Revoked {
					_ = json.NewEncoder(w).Encode(map[string]any{"token": "token-" + agent.ID, "record": f.agentJSON(agent)})
					return
				}
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "Failed to authenticate."})
		return
	}

	auth := f.authorizedAgent(r)
	if auth == nil {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/collections/agent_api_keys/records") {
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/collections/agent_api_keys/records"), "/")
		if rest == "" && r.Method == http.MethodGet {
			items := []map[string]any{}
			for _, agent := range f.agents {
				items = append(items, f.agentJSON(agent))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "perPage": 100, "totalPages": 1, "totalItems": len(items), "items": items})
			return
		}
		if rest == "" && r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := fmt.Sprintf("agent%010d", f.nextID)
			f.nextID++
			agent := &fakeAgentRecord{
				ID: id, Email: fmt.Sprint(body["email"]), Password: fmt.Sprint(body["password"]),
				Name: fmt.Sprint(body["name"]), Scopes: fmt.Sprint(body["scopes"]),
				Expires: fmt.Sprint(body["expires_at"]), Revoked: body["revoked"] == true,
			}
			if agent.Expires == "<nil>" {
				agent.Expires = ""
			}
			f.agents[id] = agent
			_ = json.NewEncoder(w).Encode(f.agentJSON(agent))
			return
		}
		agent := f.agents[rest]
		if agent == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(f.agentJSON(agent))
		case http.MethodPatch:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if value, ok := body["name"].(string); ok {
				agent.Name = value
			}
			if value, ok := body["scopes"].(string); ok {
				agent.Scopes = value
			}
			if value, ok := body["expires_at"].(string); ok {
				agent.Expires = value
			}
			if value, ok := body["revoked"].(bool); ok {
				agent.Revoked = value
			}
			_ = json.NewEncoder(w).Encode(f.agentJSON(agent))
		case http.MethodDelete:
			delete(f.agents, rest)
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}

	if strings.HasPrefix(r.URL.Path, "/api/collections/blog_posts/records") {
		rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/collections/blog_posts/records"), "/")
		if rest == "" && r.Method == http.MethodGet {
			filter := r.URL.Query().Get("filter")
			items := []map[string]any{}
			for _, post := range f.posts {
				if filter == "" || strings.Contains(filter, fmt.Sprintf("%q", post["slug"])) {
					items = append(items, post)
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"page": 1, "perPage": 100, "totalPages": 1, "totalItems": len(items), "items": items})
			return
		}
		if rest == "" && r.Method == http.MethodPost {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for _, post := range f.posts {
				if post["slug"] == body["slug"] {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"slug": map[string]any{"code": "validation_not_unique"}}})
					return
				}
			}
			id := fmt.Sprintf("post%011d", f.nextID)
			f.nextID++
			body["id"] = id
			body["collectionId"] = "blogposts"
			body["collectionName"] = "blog_posts"
			body["created"] = "2026-12-22 04:00:00.000Z"
			body["updated"] = "2026-12-22 04:00:00.000Z"
			f.posts[id] = body
			_ = json.NewEncoder(w).Encode(body)
			return
		}
		post := f.posts[rest]
		if post == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(post)
		case http.MethodPatch:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			for key, value := range body {
				post[key] = value
			}
			_ = json.NewEncoder(w).Encode(post)
		case http.MethodDelete:
			delete(f.posts, rest)
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}

	w.WriteHeader(http.StatusNotFound)
}

func setupAgentAPITest(t *testing.T) (*fakeAgentPocketBase, string) {
	t.Helper()
	fake := newFakeAgentPocketBase()
	server := httptest.NewServer(fake)
	oldPB := pb
	pb = &pbClient{baseURL: server.URL, httpClient: server.Client()}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "public.sqlite")
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE blog_posts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		title VARCHAR, slug VARCHAR UNIQUE, excerpt TEXT, content TEXT,
		featured_image VARCHAR, category VARCHAR, is_published INTEGER,
		published_at DATETIME, views_count INTEGER, created_at DATETIME,
		updated_at DATETIME, safe_content_html TEXT
	)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	t.Setenv("BRANDING_DB", dbPath)
	t.Setenv("WEB_PUBLIC", filepath.Join(dir, "public"))

	agentLimiter.mu.Lock()
	oldEvents := agentLimiter.events
	agentLimiter.events = map[string][]time.Time{}
	agentLimiter.mu.Unlock()

	t.Cleanup(func() {
		server.Close()
		pb = oldPB
		agentLimiter.mu.Lock()
		agentLimiter.events = oldEvents
		agentLimiter.mu.Unlock()
	})
	return fake, dbPath
}

func addFakeAgent(fake *fakeAgentPocketBase, prefix, secret, scopes string) string {
	id := "agent-" + prefix
	fake.agents[id] = &fakeAgentRecord{
		ID: id, Email: prefix + "@agent.local", Password: secret,
		Name: "Test Agent", Scopes: scopes,
	}
	return "kw_agent_" + prefix + "_" + secret
}

func agentTestRequest(method, path, key, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func TestAgentArticleCreatePublishUpdateDualWrite(t *testing.T) {
	fake, dbPath := setupAgentAPITest(t)
	key := addFakeAgent(fake, "abc123def456", "secretsecretsecretsecretsecret12", "articles:read,articles:create,articles:update,media:upload")

	rec := httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPost, "/api/agent/v1/articles", key,
		`{"title":"Artikel Agent Pertama","category":"Teknologi","content_markdown":"# Halo\n\nIsi **penting** <script>alert(1)</script>","status":"draft"}`))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "<script>") {
		t.Fatalf("script not sanitized: %s", rec.Body.String())
	}
	if len(fake.posts) != 1 {
		t.Fatalf("pocketbase posts=%d", len(fake.posts))
	}
	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var published int
	var content string
	if err := db.QueryRow(`SELECT is_published,safe_content_html FROM blog_posts WHERE slug='artikel-agent-pertama'`).Scan(&published, &content); err != nil {
		t.Fatal(err)
	}
	if published != 0 || !strings.Contains(content, "<strong>penting</strong>") {
		t.Fatalf("public draft published=%d content=%s", published, content)
	}

	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPost, "/api/agent/v1/articles/artikel-agent-pertama/publish", key, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("publish without scope status=%d body=%s", rec.Code, rec.Body.String())
	}

	for _, agent := range fake.agents {
		agent.Scopes += ",articles:publish,articles:delete"
	}
	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPost, "/api/agent/v1/articles/artikel-agent-pertama/publish", key, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("publish status=%d body=%s", rec.Code, rec.Body.String())
	}
	if err := db.QueryRow(`SELECT is_published FROM blog_posts WHERE slug='artikel-agent-pertama'`).Scan(&published); err != nil {
		t.Fatal(err)
	}
	if published != 1 {
		t.Fatalf("public article not published")
	}

	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPatch, "/api/agent/v1/articles/artikel-agent-pertama", key,
		`{"excerpt":"Ringkasan revisi","content_html":"<p>Revisi</p><img src=x onerror=alert(1)>"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "onerror") {
		t.Fatalf("event handler not sanitized: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPost, "/api/agent/v1/articles", key,
		`{"title":"Duplikat","slug":"artikel-agent-pertama","content_markdown":"isi","status":"draft"}`))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodDelete, "/api/agent/v1/articles/artikel-agent-pertama", key, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.posts) != 0 {
		t.Fatalf("pocketbase post not deleted")
	}
}

func TestAgentAPIRejectsRevokedExpiredAndBadScope(t *testing.T) {
	fake, _ := setupAgentAPITest(t)
	key := addFakeAgent(fake, "abc123def456", "secretsecretsecretsecretsecret12", "articles:read")
	for _, agent := range fake.agents {
		agent.Revoked = true
	}
	rec := httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodGet, "/api/agent/v1/me", key, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked status=%d", rec.Code)
	}
	for _, agent := range fake.agents {
		agent.Revoked = false
		agent.Expires = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	}
	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodGet, "/api/agent/v1/me", key, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired status=%d body=%s", rec.Code, rec.Body.String())
	}
	for _, agent := range fake.agents {
		agent.Expires = ""
	}
	rec = httptest.NewRecorder()
	agentAPIHandler(rec, agentTestRequest(http.MethodPost, "/api/agent/v1/articles", key, `{"title":"X","content_markdown":"isi"}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad scope status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestAgentMediaUpload(t *testing.T) {
	fake, _ := setupAgentAPITest(t)
	key := addFakeAgent(fake, "abc123def456", "secretsecretsecretsecretsecret12", "media:upload")
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "gambar.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0, 0, 0, 0})
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/agent/v1/media", &body)
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rec := httptest.NewRecorder()
	agentAPIHandler(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("upload status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "/storage/agent-uploads/") {
		t.Fatalf("upload response missing storage path: %s", rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("WEB_PUBLIC"), "storage", "agent-uploads")); err != nil {
		t.Fatal(err)
	}
}

func TestDashboardCreateAPIKeyShowsOnce(t *testing.T) {
	fake, _ := setupAgentAPITest(t)
	adminSessionsMu.Lock()
	oldSessions := adminSessions
	adminSessions = map[string]adminSession{
		"test-session": {
			UserID: "superuser", Email: "admin@branding.local", PBToken: "token-superuser",
			CSRFToken: "test-csrf", ExpiresAt: time.Now().Add(time.Hour),
		},
	}
	adminSessionsMu.Unlock()
	t.Cleanup(func() {
		adminSessionsMu.Lock()
		adminSessions = oldSessions
		adminSessionsMu.Unlock()
	})

	form := url.Values{
		"csrf_token":       {"test-csrf"},
		"name":             {"Jarvis Penulis"},
		"scopes":           {"articles:read", "articles:create", "articles:update"},
		"expires_days":     {"90"},
		"current_password": {"current-password-123"},
	}
	req := httptest.NewRequest(http.MethodPost, "/admin/api_keys/new", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: "test-session"})
	rec := httptest.NewRecorder()
	adminRouter(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("dashboard create status=%d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "kw_agent_") || !strings.Contains(rec.Body.String(), "hanya ditampilkan sekali") {
		t.Fatalf("created page missing one-time key warning")
	}
	if len(fake.agents) != 1 {
		t.Fatalf("agents=%d", len(fake.agents))
	}
}
