package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type adminAPIKeyRow struct {
	ID         string
	Name       string
	Prefix     string
	Scopes     []string
	ExpiresAt  string
	LastUsedAt string
	Revoked    bool
	CreatedBy  string
	Created    string
	Updated    string
}

func adminAPIKeysRouter(w http.ResponseWriter, r *http.Request, parts []string) {
	sessionToken, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	switch {
	case len(parts) == 1:
		adminAPIKeysListHandler(w, r, sess)
	case len(parts) == 2 && parts[1] == "new":
		adminAPIKeyFormHandler(w, r, sessionToken, sess, "")
	case len(parts) == 2 && parts[1] == "docs":
		adminAPIKeyDocsHandler(w, r, sess)
	case len(parts) == 3 && parts[2] == "edit" && parts[1] != "":
		adminAPIKeyFormHandler(w, r, sessionToken, sess, parts[1])
	case len(parts) == 3 && parts[2] == "delete" && parts[1] != "":
		adminAPIKeyDeleteHandler(w, r, sessionToken, sess, parts[1])
	default:
		http.NotFound(w, r)
	}
}

func apiKeyPrefixFromEmail(email string) string {
	return strings.TrimSuffix(email, "@agent.local")
}

func adminAPIKeyRowFromRecord(rec PBRecord) adminAPIKeyRow {
	scopes := []string{}
	for _, scope := range strings.Split(rec.String("scopes"), ",") {
		scope = strings.TrimSpace(scope)
		if scope != "" {
			scopes = append(scopes, scope)
		}
	}
	return adminAPIKeyRow{
		ID:         rec.ID,
		Name:       rec.String("name"),
		Prefix:     apiKeyPrefixFromEmail(rec.String("email")),
		Scopes:     scopes,
		ExpiresAt:  rec.String("expires_at"),
		LastUsedAt: rec.String("last_used_at"),
		Revoked:    rec.Bool("revoked"),
		CreatedBy:  rec.String("created_by"),
		Created:    formatPBDate(rec.Created),
		Updated:    formatPBDate(rec.Updated),
	}
}

func adminAPIKeyFlash(code string) string {
	switch code {
	case "updated":
		return "API key berhasil diperbarui."
	case "deleted":
		return "API key berhasil dihapus."
	default:
		return ""
	}
}

func adminAPIKeysListHandler(w http.ResponseWriter, r *http.Request, sess adminSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := pb.listRecords(sess.PBToken, agentAPIKeysCollection, url.Values{
		"perPage": {"100"},
		"sort":    {"-created"},
	})
	if err != nil {
		http.Error(w, "gagal memuat API keys; pastikan migration agent_api_keys sudah diterapkan", http.StatusInternalServerError)
		return
	}
	rows := make([]adminAPIKeyRow, 0, len(list.Items))
	for _, item := range list.Items {
		rows = append(rows, adminAPIKeyRowFromRecord(item))
	}
	data := map[string]any{
		"Title":       "API Keys",
		"Page":        "api_keys",
		"Rows":        rows,
		"Total":       list.TotalItems,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
		"Flash":       adminAPIKeyFlash(r.URL.Query().Get("msg")),
	}
	renderAdmin(w, adminTemplate("api_keys.tmpl"), data, http.StatusOK)
}

func selectedAgentScopes(r *http.Request) []string {
	selected := map[string]bool{}
	for _, scope := range r.PostForm["scopes"] {
		if validAgentScope(scope) {
			selected[scope] = true
		}
	}
	out := []string{}
	for _, item := range agentScopeLabels {
		if selected[item.Value] {
			out = append(out, item.Value)
		}
	}
	return out
}

func scopeSelected(scopes []string, scope string) bool {
	for _, item := range scopes {
		if item == scope {
			return true
		}
	}
	return false
}

type adminAPIKeyScopeOption struct {
	Value    string
	Label    string
	Help     string
	Selected bool
}

func adminAPIKeyScopeOptions(selected []string) []adminAPIKeyScopeOption {
	options := make([]adminAPIKeyScopeOption, 0, len(agentScopeLabels))
	for _, item := range agentScopeLabels {
		options = append(options, adminAPIKeyScopeOption{
			Value: item.Value, Label: item.Label, Help: item.Help, Selected: scopeSelected(selected, item.Value),
		})
	}
	return options
}

func renderAdminAPIKeyForm(w http.ResponseWriter, sess adminSession, action, id, name string, scopes []string, expiresAt string, revoked bool, errMsg string, status int) {
	title := "Buat API Key"
	if action == "edit" {
		title = "Ubah API Key"
	}
	expiresDate := ""
	if len(expiresAt) >= 10 {
		expiresDate = expiresAt[:10]
	}
	data := map[string]any{
		"Title":       title,
		"Page":        "api_keys",
		"Action":      action,
		"ID":          id,
		"Name":        name,
		"Scopes":      adminAPIKeyScopeOptions(scopes),
		"ExpiresDate": expiresDate,
		"Revoked":     revoked,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
		"Error":       errMsg,
	}
	renderAdmin(w, adminTemplate("api_key_form.tmpl"), data, status)
}

func parseAPIKeyExpiry(r *http.Request, action string) (string, error) {
	if action == "new" {
		days, err := strconv.Atoi(r.PostFormValue("expires_days"))
		if err != nil || days < 0 || days > 3650 {
			return "", fmt.Errorf("masa berlaku API key tidak valid")
		}
		if days == 0 {
			return "", nil
		}
		return time.Now().UTC().AddDate(0, 0, days).Format(time.RFC3339), nil
	}
	date := strings.TrimSpace(r.PostFormValue("expires_date"))
	if date == "" {
		return "", nil
	}
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil {
		return "", fmt.Errorf("tanggal kedaluwarsa tidak valid")
	}
	return parsed.Add(23*time.Hour + 59*time.Minute + 59*time.Second).UTC().Format(time.RFC3339), nil
}

func generateAgentAPIKey() (prefix, secret, full string, err error) {
	prefixBytes := make([]byte, 6)
	if _, err := rand.Read(prefixBytes); err != nil {
		return "", "", "", err
	}
	secretBytes := make([]byte, 32)
	if _, err := rand.Read(secretBytes); err != nil {
		return "", "", "", err
	}
	prefix = hex.EncodeToString(prefixBytes)
	secret = base64.RawURLEncoding.EncodeToString(secretBytes)
	full = "kw_agent_" + prefix + "_" + secret
	return prefix, secret, full, nil
}

func adminAPIKeyFormHandler(w http.ResponseWriter, r *http.Request, sessionToken string, sess adminSession, id string) {
	action := "new"
	if id != "" {
		action = "edit"
	}
	if r.Method == http.MethodGet {
		if action == "new" {
			renderAdminAPIKeyForm(w, sess, action, "", "", []string{scopeArticlesRead, scopeArticlesCreate, scopeArticlesUpdate}, "", false, "", http.StatusOK)
			return
		}
		rec, err := pb.getRecord(sess.PBToken, agentAPIKeysCollection, id)
		if err != nil {
			http.Error(w, "API key tidak ditemukan", http.StatusNotFound)
			return
		}
		row := adminAPIKeyRowFromRecord(*rec)
		renderAdminAPIKeyForm(w, sess, action, row.ID, row.Name, row.Scopes, row.ExpiresAt, row.Revoked, "", http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	name := strings.TrimSpace(r.PostFormValue("name"))
	scopes := selectedAgentScopes(r)
	revoked := r.PostFormValue("revoked") == "on"
	expiresAt, expiryErr := parseAPIKeyExpiry(r, action)
	if !validAdminCSRF(sess, r) {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, "Token keamanan tidak valid. Muat ulang halaman lalu coba lagi.", http.StatusForbidden)
		return
	}
	if err := verifyCurrentAdminPassword(sessionToken, &sess, r.PostFormValue("current_password")); err != nil {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, err.Error(), http.StatusUnauthorized)
		return
	}
	if name == "" || len(name) > 100 {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, "Nama agent wajib diisi dan maksimal 100 karakter.", http.StatusBadRequest)
		return
	}
	if len(scopes) == 0 {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, "Pilih minimal satu scope.", http.StatusBadRequest)
		return
	}
	if expiryErr != nil {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, expiryErr.Error(), http.StatusBadRequest)
		return
	}

	if action == "edit" {
		_, err := pb.updateRecord(sess.PBToken, agentAPIKeysCollection, id, map[string]interface{}{
			"name":       name,
			"scopes":     strings.Join(scopes, ","),
			"expires_at": expiresAt,
			"revoked":    revoked,
		})
		if err != nil {
			renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, "Gagal memperbarui API key.", http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/admin/api_keys?msg=updated", http.StatusFound)
		return
	}

	prefix, secret, fullKey, err := generateAgentAPIKey()
	if err != nil {
		http.Error(w, "gagal membuat API key", http.StatusInternalServerError)
		return
	}
	rec, err := pb.createRecord(sess.PBToken, agentAPIKeysCollection, map[string]interface{}{
		"email":           prefix + "@agent.local",
		"password":        secret,
		"passwordConfirm": secret,
		"verified":        true,
		"emailVisibility": false,
		"name":            name,
		"scopes":          strings.Join(scopes, ","),
		"expires_at":      expiresAt,
		"last_used_at":    "",
		"revoked":         false,
		"created_by":      sess.Email,
	})
	if err != nil {
		renderAdminAPIKeyForm(w, sess, action, id, name, scopes, expiresAt, revoked, "Gagal membuat API key.", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	data := map[string]any{
		"Title":       "API Key Dibuat",
		"Page":        "api_keys",
		"Name":        name,
		"Prefix":      prefix,
		"APIKey":      fullKey,
		"Scopes":      scopes,
		"ExpiresAt":   expiresAt,
		"RecordID":    rec.ID,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
	}
	renderAdmin(w, adminTemplate("api_key_created.tmpl"), data, http.StatusCreated)
}

func renderAdminAPIKeyDelete(w http.ResponseWriter, sess adminSession, row adminAPIKeyRow, errMsg string, status int) {
	data := map[string]any{
		"Title":       "Hapus API Key",
		"Page":        "api_keys",
		"Key":         row,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
		"Error":       errMsg,
	}
	renderAdmin(w, adminTemplate("api_key_delete.tmpl"), data, status)
}

func adminAPIKeyDeleteHandler(w http.ResponseWriter, r *http.Request, sessionToken string, sess adminSession, id string) {
	rec, err := pb.getRecord(sess.PBToken, agentAPIKeysCollection, id)
	if err != nil {
		http.Error(w, "API key tidak ditemukan", http.StatusNotFound)
		return
	}
	row := adminAPIKeyRowFromRecord(*rec)
	if r.Method == http.MethodGet {
		renderAdminAPIKeyDelete(w, sess, row, "", http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !validAdminCSRF(sess, r) {
		renderAdminAPIKeyDelete(w, sess, row, "Token keamanan tidak valid. Muat ulang halaman lalu coba lagi.", http.StatusForbidden)
		return
	}
	if err := verifyCurrentAdminPassword(sessionToken, &sess, r.PostFormValue("current_password")); err != nil {
		renderAdminAPIKeyDelete(w, sess, row, err.Error(), http.StatusUnauthorized)
		return
	}
	if err := pb.deleteRecord(sess.PBToken, agentAPIKeysCollection, id); err != nil {
		renderAdminAPIKeyDelete(w, sess, row, "Gagal menghapus API key.", http.StatusBadRequest)
		return
	}
	http.Redirect(w, r, "/admin/api_keys?msg=deleted", http.StatusFound)
}

func adminAPIKeyDocsHandler(w http.ResponseWriter, r *http.Request, sess adminSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	data := map[string]any{
		"Title":       "Dokumentasi Agent API",
		"Page":        "api_keys",
		"Scopes":      adminAPIKeyScopeOptions(nil),
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
	}
	renderAdmin(w, adminTemplate("api_docs.tmpl"), data, http.StatusOK)
}
