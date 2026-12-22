package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakePBUser struct {
	ID       string
	Email    string
	Password string
	Verified bool
}

type fakePocketBase struct {
	mu     sync.Mutex
	users  map[string]*fakePBUser
	nextID int
}

func newFakePocketBase() *fakePocketBase {
	return &fakePocketBase{
		users: map[string]*fakePBUser{
			"user000000000001": {
				ID:       "user000000000001",
				Email:    "admin@branding.local",
				Password: "current-password-123",
				Verified: true,
			},
		},
		nextID: 2,
	}
}

func (f *fakePocketBase) recordJSON(u *fakePBUser) map[string]any {
	return map[string]any{
		"id":              u.ID,
		"collectionId":    "_superusers",
		"collectionName":  "_superusers",
		"email":           u.Email,
		"emailVisibility": true,
		"verified":        u.Verified,
		"created":         "2026-12-22 10:00:00.000Z",
		"updated":         "2026-12-22 10:00:00.000Z",
	}
}

func (f *fakePocketBase) authorized(r *http.Request) bool {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !strings.HasPrefix(token, "token-") {
		return false
	}
	_, ok := f.users[strings.TrimPrefix(token, "token-")]
	return ok
}

func (f *fakePocketBase) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")

	if r.URL.Path == "/api/collections/_superusers/auth-with-password" && r.Method == http.MethodPost {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, u := range f.users {
			if strings.EqualFold(u.Email, body["identity"]) && u.Password == body["password"] {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"token":  "token-" + u.ID,
					"record": f.recordJSON(u),
				})
				return
			}
		}
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "Failed to authenticate."})
		return
	}

	if !strings.HasPrefix(r.URL.Path, "/api/collections/_superusers/records") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if !f.authorized(r) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/collections/_superusers/records")
	rest = strings.Trim(rest, "/")

	if rest == "" && r.Method == http.MethodGet {
		ids := make([]string, 0, len(f.users))
		for id := range f.users {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		items := []map[string]any{}
		for _, id := range ids {
			items = append(items, f.recordJSON(f.users[id]))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"page":       1,
			"perPage":    100,
			"totalPages": 1,
			"totalItems": len(items),
			"items":      items,
		})
		return
	}

	if rest == "" && r.Method == http.MethodPost {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		email, _ := body["email"].(string)
		for _, u := range f.users {
			if strings.EqualFold(u.Email, email) {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": map[string]any{"email": map[string]any{"code": "validation_not_unique"}},
				})
				return
			}
		}
		id := fmt.Sprintf("user%012d", f.nextID)
		f.nextID++
		password, _ := body["password"].(string)
		verified, _ := body["verified"].(bool)
		u := &fakePBUser{ID: id, Email: email, Password: password, Verified: verified}
		f.users[id] = u
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(f.recordJSON(u))
		return
	}

	u := f.users[rest]
	if u == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
		_ = json.NewEncoder(w).Encode(f.recordJSON(u))
	case http.MethodPatch:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if email, ok := body["email"].(string); ok {
			for _, other := range f.users {
				if other.ID != u.ID && strings.EqualFold(other.Email, email) {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"data": map[string]any{"email": map[string]any{"code": "validation_not_unique"}},
					})
					return
				}
			}
			u.Email = email
		}
		if password, ok := body["password"].(string); ok && password != "" {
			u.Password = password
		}
		if verified, ok := body["verified"].(bool); ok {
			u.Verified = verified
		}
		_ = json.NewEncoder(w).Encode(f.recordJSON(u))
	case http.MethodDelete:
		delete(f.users, rest)
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func setupAdminUsersTest(t *testing.T) (*fakePocketBase, string, string) {
	t.Helper()
	fake := newFakePocketBase()
	server := httptest.NewServer(fake)
	oldPB := pb
	pb = &pbClient{baseURL: server.URL, httpClient: server.Client()}

	adminSessionsMu.Lock()
	oldSessions := adminSessions
	adminSessions = map[string]adminSession{
		"test-session": {
			UserID:    "user000000000001",
			Email:     "admin@branding.local",
			PBToken:   "token-user000000000001",
			CSRFToken: "test-csrf",
			ExpiresAt: time.Now().Add(time.Hour),
		},
	}
	adminSessionsMu.Unlock()

	loginAttemptsMu.Lock()
	oldAttempts := loginAttempts
	loginAttempts = map[string]*loginAttempt{}
	loginAttemptsMu.Unlock()

	t.Cleanup(func() {
		server.Close()
		pb = oldPB
		adminSessionsMu.Lock()
		adminSessions = oldSessions
		adminSessionsMu.Unlock()
		loginAttemptsMu.Lock()
		loginAttempts = oldAttempts
		loginAttemptsMu.Unlock()
	})
	return fake, "test-session", "test-csrf"
}

func adminTestRequest(method, path, session string, form url.Values) *http.Request {
	var body *strings.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	} else {
		body = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, body)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: adminSessionCookie, Value: session})
	}
	return req
}

func TestAdminUsersListShowsCurrentAndWarning(t *testing.T) {
	_, session, _ := setupAdminUsersTest(t)
	rec := httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodGet, "/admin/users", session, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{"admin@branding.local", "Akun kamu", "akses penuh", "+ Tambah User"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q", want)
		}
	}
}

func TestAdminUserCreateRequiresCSRFAndCurrentPassword(t *testing.T) {
	fake, session, csrf := setupAdminUsersTest(t)
	form := url.Values{
		"csrf_token":       {"wrong"},
		"email":            {"editor@example.com"},
		"password":         {"editor-password-123"},
		"password_confirm": {"editor-password-123"},
		"verified":         {"on"},
		"current_password": {"current-password-123"},
	}
	rec := httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/new", session, form))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad csrf status=%d", rec.Code)
	}

	form.Set("csrf_token", csrf)
	form.Set("current_password", "wrong-password")
	rec = httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/new", session, form))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current password status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.users) != 1 {
		t.Fatalf("user created despite failed guards: %d", len(fake.users))
	}

	form.Set("current_password", "current-password-123")
	rec = httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/new", session, form))
	if rec.Code != http.StatusFound {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.users) != 2 {
		t.Fatalf("users=%d", len(fake.users))
	}
}

func TestAdminUserDeleteGuardsSelfAndLast(t *testing.T) {
	fake, session, csrf := setupAdminUsersTest(t)
	form := url.Values{
		"csrf_token":       {csrf},
		"current_password": {"current-password-123"},
	}
	rec := httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/user000000000001/delete", session, form))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete self/last status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.users) != 1 {
		t.Fatalf("last user deleted")
	}

	fake.users["user000000000002"] = &fakePBUser{
		ID:       "user000000000002",
		Email:    "editor@example.com",
		Password: "editor-password-123",
		Verified: true,
	}
	rec = httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/user000000000001/delete", session, form))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("delete self status=%d", rec.Code)
	}

	rec = httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/user000000000002/delete", session, form))
	if rec.Code != http.StatusFound {
		t.Fatalf("delete other status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(fake.users) != 1 {
		t.Fatalf("other user not deleted")
	}
}

func TestAdminUserEditSelfRefreshesSessionEmail(t *testing.T) {
	fake, session, csrf := setupAdminUsersTest(t)
	form := url.Values{
		"csrf_token":       {csrf},
		"email":            {"owner@example.com"},
		"password":         {"new-owner-password-123"},
		"password_confirm": {"new-owner-password-123"},
		"verified":         {"on"},
		"current_password": {"current-password-123"},
	}
	rec := httptest.NewRecorder()
	adminRouter(rec, adminTestRequest(http.MethodPost, "/admin/users/user000000000001/edit", session, form))
	if rec.Code != http.StatusFound {
		t.Fatalf("edit status=%d body=%s", rec.Code, rec.Body.String())
	}
	u := fake.users["user000000000001"]
	if u.Email != "owner@example.com" || u.Password != "new-owner-password-123" {
		t.Fatalf("user not updated: %+v", u)
	}
	adminSessionsMu.Lock()
	sess := adminSessions[session]
	adminSessionsMu.Unlock()
	if sess.Email != "owner@example.com" {
		t.Fatalf("session email=%q", sess.Email)
	}
}

func TestValidateAdminUserInput(t *testing.T) {
	tests := []struct {
		email, password, confirm string
		require                  bool
		wantErr                  bool
	}{
		{"bad-email", "long-password-123", "long-password-123", true, true},
		{"a@example.com", "short", "short", true, true},
		{"a@example.com", "long-password-123", "different-password", true, true},
		{"a@example.com", "", "", true, true},
		{"a@example.com", "", "", false, false},
		{"a@example.com", "long-password-123", "long-password-123", true, false},
	}
	for _, tc := range tests {
		msg := validateAdminUserInput(tc.email, tc.password, tc.confirm, tc.require)
		if (msg != "") != tc.wantErr {
			t.Fatalf("validate(%q,%q,%q,%v)=%q", tc.email, tc.password, tc.confirm, tc.require, msg)
		}
	}
}

func TestAdminLogoutDeletesServerSession(t *testing.T) {
	_, session, csrf := setupAdminUsersTest(t)
	form := url.Values{"csrf_token": {csrf}}
	rec := httptest.NewRecorder()
	adminLogoutHandler(rec, adminTestRequest(http.MethodPost, "/admin/logout", session, form))
	if rec.Code != http.StatusFound {
		t.Fatalf("logout status=%d", rec.Code)
	}
	adminSessionsMu.Lock()
	_, exists := adminSessions[session]
	adminSessionsMu.Unlock()
	if exists {
		t.Fatalf("server session still exists after logout")
	}
}
