package main

import (
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
)

const (
	superusersCollection   = "_superusers"
	minAdminPasswordLength = 12
)

// Serialize user mutations in this process so two concurrent deletes cannot
// race past the "keep at least one superuser" guard.
var adminUsersMu sync.Mutex

type adminUserRow struct {
	ID        string
	Email     string
	Verified  bool
	Created   string
	Updated   string
	IsCurrent bool
}

func adminUsersRouter(w http.ResponseWriter, r *http.Request, parts []string) {
	sessionToken, sess, ok := requireAdminSession(w, r)
	if !ok {
		return
	}
	switch {
	case len(parts) == 1:
		adminUsersListHandler(w, r, sess)
	case len(parts) == 2 && parts[1] == "new":
		adminUserFormHandler(w, r, sessionToken, sess, "")
	case len(parts) == 3 && parts[2] == "edit" && parts[1] != "":
		adminUserFormHandler(w, r, sessionToken, sess, parts[1])
	case len(parts) == 3 && parts[2] == "delete" && parts[1] != "":
		adminUserDeleteHandler(w, r, sessionToken, sess, parts[1])
	default:
		http.NotFound(w, r)
	}
}

func adminUserFlash(code string) string {
	switch code {
	case "created":
		return "User berhasil ditambahkan."
	case "updated":
		return "User berhasil diperbarui."
	case "deleted":
		return "User berhasil dihapus."
	default:
		return ""
	}
}

func formatPBDate(value string) string {
	value = strings.Replace(value, "T", " ", 1)
	if len(value) >= 16 {
		return value[:16]
	}
	return value
}

func adminUserRowFromRecord(rec PBRecord, currentUserID string) adminUserRow {
	return adminUserRow{
		ID:        rec.ID,
		Email:     rec.String("email"),
		Verified:  rec.Bool("verified"),
		Created:   formatPBDate(rec.Created),
		Updated:   formatPBDate(rec.Updated),
		IsCurrent: rec.ID == currentUserID,
	}
}

func adminUsersListHandler(w http.ResponseWriter, r *http.Request, sess adminSession) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, err := pb.listRecords(sess.PBToken, superusersCollection, url.Values{
		"perPage": {"100"},
		"sort":    {"created"},
	})
	if err != nil {
		http.Error(w, "gagal memuat daftar user", http.StatusInternalServerError)
		return
	}
	rows := make([]adminUserRow, 0, len(list.Items))
	for _, item := range list.Items {
		rows = append(rows, adminUserRowFromRecord(item, sess.UserID))
	}
	data := map[string]any{
		"Title":       "Users",
		"Page":        "users",
		"Rows":        rows,
		"Total":       list.TotalItems,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
		"Flash":       adminUserFlash(r.URL.Query().Get("msg")),
	}
	renderAdmin(w, adminTemplate("users.tmpl"), data, http.StatusOK)
}

func validateAdminUserInput(email, password, passwordConfirm string, requirePassword bool) string {
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || !strings.Contains(email, "@") {
		return "Format email tidak valid."
	}
	if requirePassword && password == "" {
		return "Password wajib diisi."
	}
	if password != "" && len(password) < minAdminPasswordLength {
		return fmt.Sprintf("Password minimal %d karakter.", minAdminPasswordLength)
	}
	if password != passwordConfirm {
		return "Konfirmasi password tidak sama."
	}
	return ""
}

func friendlyPBUserError(err error) string {
	status := pbErrorStatus(err)
	body := ""
	if e, ok := err.(*pbError); ok {
		body = strings.ToLower(e.Body)
	}
	switch {
	case strings.Contains(body, "validation_not_unique") || strings.Contains(body, "already exists") || strings.Contains(body, "must be unique"):
		return "Email sudah dipakai user lain."
	case strings.Contains(body, "validation_invalid_email"):
		return "Format email tidak valid."
	case strings.Contains(body, "validation_min_text_constraint") && strings.Contains(body, "password"):
		return fmt.Sprintf("Password minimal %d karakter.", minAdminPasswordLength)
	case status == http.StatusNotFound:
		return "User tidak ditemukan."
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "Sesi tidak valid. Silakan login ulang."
	default:
		return "Gagal menyimpan user. Coba lagi."
	}
}

// verifyCurrentAdminPassword re-authenticates the signed-in superuser before
// a sensitive user-management mutation and refreshes the session API token.
func verifyCurrentAdminPassword(sessionToken string, sess *adminSession, currentPassword string) error {
	if currentPassword == "" {
		return fmt.Errorf("password saat ini wajib diisi")
	}
	auth, err := pb.authWithPassword(sess.Email, currentPassword)
	if err != nil {
		return fmt.Errorf("password saat ini salah")
	}
	if auth.Record.ID != sess.UserID {
		return fmt.Errorf("identitas sesi tidak cocok")
	}
	sess.PBToken = auth.Token
	updateAdminSession(sessionToken, func(s *adminSession) {
		s.PBToken = auth.Token
	})
	return nil
}

func renderAdminUserForm(w http.ResponseWriter, sess adminSession, action, id, email string, verified bool, errMsg string, status int) {
	title := "Tambah User"
	if action == "edit" {
		title = "Ubah User"
	}
	data := map[string]any{
		"Title":             title,
		"Page":              "users",
		"Action":            action,
		"ID":                id,
		"Email":             email,
		"Verified":          verified,
		"IsCurrent":         id != "" && id == sess.UserID,
		"MinPasswordLength": minAdminPasswordLength,
		"CurrentUser":       sess.Email,
		"CSRFToken":         sess.CSRFToken,
		"Error":             errMsg,
	}
	renderAdmin(w, adminTemplate("user_form.tmpl"), data, status)
}

func adminUserFormHandler(w http.ResponseWriter, r *http.Request, sessionToken string, sess adminSession, id string) {
	action := "new"
	if id != "" {
		action = "edit"
	}

	if r.Method == http.MethodGet {
		if action == "new" {
			renderAdminUserForm(w, sess, action, "", "", true, "", http.StatusOK)
			return
		}
		rec, err := pb.getRecord(sess.PBToken, superusersCollection, id)
		if err != nil {
			http.Error(w, friendlyPBUserError(err), http.StatusNotFound)
			return
		}
		renderAdminUserForm(w, sess, action, rec.ID, rec.String("email"), rec.Bool("verified"), "", http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	adminUsersMu.Lock()
	defer adminUsersMu.Unlock()

	email := strings.ToLower(strings.TrimSpace(r.PostFormValue("email")))
	password := r.PostFormValue("password")
	passwordConfirm := r.PostFormValue("password_confirm")
	verified := r.PostFormValue("verified") == "on"

	if !validAdminCSRF(sess, r) {
		renderAdminUserForm(w, sess, action, id, email, verified, "Token keamanan tidak valid. Muat ulang halaman lalu coba lagi.", http.StatusForbidden)
		return
	}
	if err := verifyCurrentAdminPassword(sessionToken, &sess, r.PostFormValue("current_password")); err != nil {
		renderAdminUserForm(w, sess, action, id, email, verified, err.Error(), http.StatusUnauthorized)
		return
	}
	if msg := validateAdminUserInput(email, password, passwordConfirm, action == "new"); msg != "" {
		renderAdminUserForm(w, sess, action, id, email, verified, msg, http.StatusBadRequest)
		return
	}

	payload := map[string]interface{}{
		"email":           email,
		"emailVisibility": true,
	}
	if password != "" {
		payload["password"] = password
		payload["passwordConfirm"] = passwordConfirm
	}

	if action == "new" {
		if _, err := pb.createRecord(sess.PBToken, superusersCollection, payload); err != nil {
			renderAdminUserForm(w, sess, action, id, email, verified, friendlyPBUserError(err), http.StatusBadRequest)
			return
		}
		http.Redirect(w, r, "/admin/users?msg=created", http.StatusFound)
		return
	}

	before, err := pb.getRecord(sess.PBToken, superusersCollection, id)
	if err != nil {
		renderAdminUserForm(w, sess, action, id, email, verified, friendlyPBUserError(err), http.StatusNotFound)
		return
	}
	if _, err := pb.updateRecord(sess.PBToken, superusersCollection, id, payload); err != nil {
		renderAdminUserForm(w, sess, action, id, email, verified, friendlyPBUserError(err), http.StatusBadRequest)
		return
	}

	credentialsChanged := password != "" || !strings.EqualFold(before.String("email"), email)
	if id == sess.UserID {
		// Changing our own email/password can invalidate the old PocketBase
		// token, so immediately re-authenticate with the effective password.
		effectivePassword := password
		if effectivePassword == "" {
			effectivePassword = r.PostFormValue("current_password")
		}
		auth, err := pb.authWithPassword(email, effectivePassword)
		if err != nil {
			clearAdminSession(w, r)
			http.Redirect(w, r, "/admin/login", http.StatusFound)
			return
		}
		sess.Email = email
		sess.PBToken = auth.Token
		updateAdminSession(sessionToken, func(s *adminSession) {
			s.Email = email
			s.PBToken = auth.Token
		})
		if password != "" {
			invalidateAdminSessionsForUser(id, sessionToken)
		}
	} else if credentialsChanged {
		invalidateAdminSessionsForUser(id, "")
	}
	http.Redirect(w, r, "/admin/users?msg=updated", http.StatusFound)
}

func renderAdminUserDelete(w http.ResponseWriter, sess adminSession, row adminUserRow, total int, errMsg string, status int) {
	data := map[string]any{
		"Title":       "Hapus User",
		"Page":        "users",
		"User":        row,
		"Total":       total,
		"CanDelete":   !row.IsCurrent && total > 1,
		"CurrentUser": sess.Email,
		"CSRFToken":   sess.CSRFToken,
		"Error":       errMsg,
	}
	renderAdmin(w, adminTemplate("user_delete.tmpl"), data, status)
}

func adminUserDeleteHandler(w http.ResponseWriter, r *http.Request, sessionToken string, sess adminSession, id string) {
	if r.Method == http.MethodGet {
		rec, err := pb.getRecord(sess.PBToken, superusersCollection, id)
		if err != nil {
			http.Error(w, friendlyPBUserError(err), http.StatusNotFound)
			return
		}
		list, err := pb.listRecords(sess.PBToken, superusersCollection, url.Values{"perPage": {"1"}})
		if err != nil {
			http.Error(w, "gagal memuat daftar user", http.StatusInternalServerError)
			return
		}
		renderAdminUserDelete(w, sess, adminUserRowFromRecord(*rec, sess.UserID), list.TotalItems, "", http.StatusOK)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	adminUsersMu.Lock()
	defer adminUsersMu.Unlock()

	rec, err := pb.getRecord(sess.PBToken, superusersCollection, id)
	if err != nil {
		http.Error(w, friendlyPBUserError(err), http.StatusNotFound)
		return
	}
	list, err := pb.listRecords(sess.PBToken, superusersCollection, url.Values{"perPage": {"1"}})
	if err != nil {
		http.Error(w, "gagal memuat daftar user", http.StatusInternalServerError)
		return
	}
	row := adminUserRowFromRecord(*rec, sess.UserID)

	if !validAdminCSRF(sess, r) {
		renderAdminUserDelete(w, sess, row, list.TotalItems, "Token keamanan tidak valid. Muat ulang halaman lalu coba lagi.", http.StatusForbidden)
		return
	}
	if err := verifyCurrentAdminPassword(sessionToken, &sess, r.PostFormValue("current_password")); err != nil {
		renderAdminUserDelete(w, sess, row, list.TotalItems, err.Error(), http.StatusUnauthorized)
		return
	}
	if id == sess.UserID {
		renderAdminUserDelete(w, sess, row, list.TotalItems, "Akun yang sedang login tidak bisa dihapus.", http.StatusBadRequest)
		return
	}
	if list.TotalItems <= 1 {
		renderAdminUserDelete(w, sess, row, list.TotalItems, "Superuser terakhir tidak bisa dihapus.", http.StatusBadRequest)
		return
	}
	if err := pb.deleteRecord(sess.PBToken, superusersCollection, id); err != nil {
		renderAdminUserDelete(w, sess, row, list.TotalItems, friendlyPBUserError(err), http.StatusBadRequest)
		return
	}
	invalidateAdminSessionsForUser(id, "")
	http.Redirect(w, r, "/admin/users?msg=deleted", http.StatusFound)
}
