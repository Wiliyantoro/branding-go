package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	_ "modernc.org/sqlite"
)

const (
	agentAPIKeysCollection = "agent_api_keys"
	scopeArticlesRead      = "articles:read"
	scopeArticlesCreate    = "articles:create"
	scopeArticlesUpdate    = "articles:update"
	scopeArticlesPublish   = "articles:publish"
	scopeArticlesDelete    = "articles:delete"
	scopeMediaUpload       = "media:upload"
)

var agentScopeLabels = []struct {
	Value string
	Label string
	Help  string
}{
	{scopeArticlesRead, "Baca artikel", "Melihat daftar dan isi artikel, termasuk draft."},
	{scopeArticlesCreate, "Buat artikel", "Membuat artikel baru sebagai draft atau published bila juga punya izin publish."},
	{scopeArticlesUpdate, "Edit artikel", "Mengubah judul, isi, kategori, gambar, dan excerpt artikel."},
	{scopeArticlesPublish, "Publish / unpublish", "Menerbitkan artikel dan menariknya kembali menjadi draft."},
	{scopeArticlesDelete, "Hapus artikel", "Menghapus artikel permanen dari dashboard dan situs publik."},
	{scopeMediaUpload, "Upload gambar", "Mengunggah gambar untuk dipakai sebagai featured image atau gambar isi artikel."},
}

func validAgentScope(scope string) bool {
	for _, item := range agentScopeLabels {
		if item.Value == scope {
			return true
		}
	}
	return false
}

type agentIdentity struct {
	ID        string
	Name      string
	Email     string
	Prefix    string
	Scopes    map[string]bool
	ExpiresAt string
	PBToken   string
	Record    PBRecord
}

func (a *agentIdentity) hasScope(scope string) bool {
	return a != nil && a.Scopes[scope]
}

func (a *agentIdentity) scopeList() []string {
	out := []string{}
	for _, item := range agentScopeLabels {
		if a.Scopes[item.Value] {
			out = append(out, item.Value)
		}
	}
	return out
}

type agentAPIError struct {
	Status  int
	Code    string
	Message string
}

func (e *agentAPIError) Error() string { return e.Message }

func newAgentAPIError(status int, code, message string) *agentAPIError {
	return &agentAPIError{Status: status, Code: code, Message: message}
}

func writeAgentJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeAgentError(w http.ResponseWriter, err error) {
	var apiErr *agentAPIError
	if errors.As(err, &apiErr) {
		writeAgentJSON(w, apiErr.Status, map[string]any{
			"error": map[string]any{"code": apiErr.Code, "message": apiErr.Message},
		})
		return
	}
	writeAgentJSON(w, http.StatusInternalServerError, map[string]any{
		"error": map[string]any{"code": "internal_error", "message": "Terjadi kesalahan internal."},
	})
}

// ---------- rate limit ----------

type agentRateLimiter struct {
	mu     sync.Mutex
	events map[string][]time.Time
}

var agentLimiter = &agentRateLimiter{events: map[string][]time.Time{}}

func (l *agentRateLimiter) allow(key string, limit int, window time.Duration) bool {
	now := time.Now()
	cutoff := now.Add(-window)
	l.mu.Lock()
	defer l.mu.Unlock()
	events := l.events[key]
	kept := events[:0]
	for _, event := range events {
		if event.After(cutoff) {
			kept = append(kept, event)
		}
	}
	if len(kept) >= limit {
		l.events[key] = kept
		return false
	}
	l.events[key] = append(kept, now)
	if len(l.events) > 5000 {
		for k, values := range l.events {
			if len(values) == 0 || values[len(values)-1].Before(cutoff) {
				delete(l.events, k)
			}
		}
	}
	return true
}

// ---------- auth ----------

var agentAPIKeyPattern = regexp.MustCompile(`^kw_agent_([a-z0-9]{12})_([A-Za-z0-9_-]{32,})$`)

func parseAgentAPIKey(value string) (prefix, secret string, ok bool) {
	matches := agentAPIKeyPattern.FindStringSubmatch(strings.TrimSpace(value))
	if len(matches) != 3 {
		return "", "", false
	}
	return matches[1], matches[2], true
}

func agentAPIKeyFromRequest(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.Header.Get("X-API-Key"))
}

func authenticateAgent(r *http.Request) (*agentIdentity, error) {
	prefix, secret, ok := parseAgentAPIKey(agentAPIKeyFromRequest(r))
	if !ok {
		return nil, newAgentAPIError(http.StatusUnauthorized, "invalid_api_key", "API key tidak valid.")
	}
	if !agentLimiter.allow("auth|"+adminClientIP(r)+"|"+prefix, 30, time.Minute) {
		return nil, newAgentAPIError(http.StatusTooManyRequests, "rate_limited", "Terlalu banyak percobaan autentikasi. Coba lagi nanti.")
	}
	email := prefix + "@agent.local"
	auth, err := pb.authWithPasswordCollection(agentAPIKeysCollection, email, secret)
	if err != nil {
		return nil, newAgentAPIError(http.StatusUnauthorized, "invalid_api_key", "API key tidak valid atau sudah di-revoke.")
	}
	rec := auth.Record
	if rec.Bool("revoked") {
		return nil, newAgentAPIError(http.StatusUnauthorized, "api_key_revoked", "API key sudah di-revoke.")
	}
	expiresAt := strings.TrimSpace(rec.String("expires_at"))
	if expiresAt != "" {
		expiry, err := time.Parse(time.RFC3339, expiresAt)
		if err != nil || time.Now().After(expiry) {
			return nil, newAgentAPIError(http.StatusUnauthorized, "api_key_expired", "API key sudah kedaluwarsa.")
		}
	}
	scopes := map[string]bool{}
	for _, scope := range strings.Split(rec.String("scopes"), ",") {
		scope = strings.TrimSpace(scope)
		if validAgentScope(scope) {
			scopes[scope] = true
		}
	}
	identity := &agentIdentity{
		ID:        rec.ID,
		Name:      rec.String("name"),
		Email:     rec.String("email"),
		Prefix:    prefix,
		Scopes:    scopes,
		ExpiresAt: expiresAt,
		PBToken:   auth.Token,
		Record:    rec,
	}
	if !agentLimiter.allow("key|"+identity.ID, 120, time.Minute) {
		return nil, newAgentAPIError(http.StatusTooManyRequests, "rate_limited", "Rate limit API key tercapai. Coba lagi nanti.")
	}
	updateAgentLastUsed(identity)
	return identity, nil
}

func updateAgentLastUsed(identity *agentIdentity) {
	last := strings.TrimSpace(identity.Record.String("last_used_at"))
	if last != "" {
		if parsed, err := time.Parse(time.RFC3339, last); err == nil && time.Since(parsed) < 5*time.Minute {
			return
		}
	}
	go func() {
		_, _ = pb.updateRecord(identity.PBToken, agentAPIKeysCollection, identity.ID, map[string]interface{}{
			"last_used_at": time.Now().UTC().Format(time.RFC3339),
		})
	}()
}

func requireAgentScope(identity *agentIdentity, scope string) error {
	if !identity.hasScope(scope) {
		return newAgentAPIError(http.StatusForbidden, "insufficient_scope", "API key tidak memiliki scope "+scope+".")
	}
	return nil
}

// ---------- article model ----------

type agentArticle struct {
	ID               int64  `json:"id,omitempty"`
	PocketBaseID     string `json:"pocketbase_id,omitempty"`
	Title            string `json:"title"`
	Slug             string `json:"slug"`
	Excerpt          string `json:"excerpt"`
	ContentHTML      string `json:"content_html,omitempty"`
	Category         string `json:"category"`
	FeaturedImageURL string `json:"featured_image_url"`
	Status           string `json:"status"`
	IsPublished      bool   `json:"is_published"`
	PublishedAt      string `json:"published_at"`
	ViewsCount       int    `json:"views_count"`
	PublicURL        string `json:"public_url"`
	DashboardURL     string `json:"dashboard_url"`
	CreatedAt        string `json:"created_at,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

type agentArticleInput struct {
	Title            *string `json:"title"`
	Slug             *string `json:"slug"`
	Excerpt          *string `json:"excerpt"`
	Category         *string `json:"category"`
	FeaturedImageURL *string `json:"featured_image_url"`
	FeaturedImage    *string `json:"featured_image"`
	ContentMarkdown  *string `json:"content_markdown"`
	ContentHTML      *string `json:"content_html"`
	Status           *string `json:"status"`
	IsPublished      *bool   `json:"is_published"`
	PublishedAt      *string `json:"published_at"`
}

func (a *agentArticle) refreshDerived() {
	if a.IsPublished {
		a.Status = "published"
	} else {
		a.Status = "draft"
	}
	a.PublicURL = "https://info.kgwilly.my.id/blog/" + a.Slug
	a.DashboardURL = "https://kelola-info.kgwilly.my.id/admin/blog_posts"
}

func slugifyAgentTitle(title string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(title)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case unicode.IsLetter(r) || unicode.IsNumber(r):
			// Drop non-ASCII letters; Indonesian titles are normally ASCII.
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 120 {
		slug = strings.Trim(slug[:120], "-")
	}
	return slug
}

var agentSlugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

var agentHTMLPolicy = func() *bluemonday.Policy {
	policy := bluemonday.UGCPolicy()
	policy.AllowAttrs("class").OnElements("code", "pre", "span", "div")
	policy.AllowAttrs("id").OnElements("h2", "h3", "h4")
	return policy
}()

func renderAgentContent(input agentArticleInput) (string, error) {
	if input.ContentMarkdown != nil && input.ContentHTML != nil {
		return "", newAgentAPIError(http.StatusBadRequest, "validation_error", "Isi salah satu dari content_markdown atau content_html, bukan keduanya.")
	}
	if input.ContentMarkdown != nil {
		md := goldmark.New(
			goldmark.WithExtensions(extension.GFM),
			goldmark.WithParserOptions(parser.WithAutoHeadingID()),
		)
		var buf bytes.Buffer
		if err := md.Convert([]byte(*input.ContentMarkdown), &buf); err != nil {
			return "", newAgentAPIError(http.StatusBadRequest, "validation_error", "Markdown tidak bisa diproses.")
		}
		return agentHTMLPolicy.Sanitize(buf.String()), nil
	}
	if input.ContentHTML != nil {
		return agentHTMLPolicy.Sanitize(*input.ContentHTML), nil
	}
	return "", nil
}

func plainTextExcerpt(htmlContent string) string {
	text := bluemonday.StrictPolicy().Sanitize(htmlContent)
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 200 {
		text = strings.TrimSpace(text[:200]) + "..."
	}
	return text
}

func parseAgentPublishedAt(value string) (time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Now().UTC(), nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UTC(), nil
		}
	}
	return time.Time{}, newAgentAPIError(http.StatusBadRequest, "validation_error", "published_at harus format RFC3339, contoh 2026-12-22T04:00:00Z.")
}

func validateAgentArticle(article *agentArticle) error {
	article.Title = strings.TrimSpace(article.Title)
	article.Excerpt = strings.TrimSpace(article.Excerpt)
	article.Category = strings.TrimSpace(article.Category)
	article.FeaturedImageURL = strings.TrimSpace(article.FeaturedImageURL)
	if article.Title == "" || len(article.Title) > 200 {
		return newAgentAPIError(http.StatusBadRequest, "validation_error", "title wajib diisi dan maksimal 200 karakter.")
	}
	if !agentSlugPattern.MatchString(article.Slug) || len(article.Slug) > 160 {
		return newAgentAPIError(http.StatusBadRequest, "validation_error", "slug hanya boleh huruf kecil, angka, dan tanda hubung.")
	}
	if len(article.Excerpt) > 500 {
		return newAgentAPIError(http.StatusBadRequest, "validation_error", "excerpt maksimal 500 karakter.")
	}
	if article.Category == "" {
		article.Category = "Artikel"
	}
	if len(article.Category) > 80 {
		return newAgentAPIError(http.StatusBadRequest, "validation_error", "category maksimal 80 karakter.")
	}
	if len(article.ContentHTML) > 60000 {
		return newAgentAPIError(http.StatusBadRequest, "validation_error", "content maksimal 60000 karakter setelah dirender.")
	}
	if article.FeaturedImageURL != "" {
		if strings.HasPrefix(article.FeaturedImageURL, "/storage/") {
			// local uploaded media
		} else {
			parsed, err := url.Parse(article.FeaturedImageURL)
			if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
				return newAgentAPIError(http.StatusBadRequest, "validation_error", "featured_image_url harus URL http/https atau path /storage/... hasil upload media.")
			}
		}
	}
	if article.Excerpt == "" && article.ContentHTML != "" {
		article.Excerpt = plainTextExcerpt(article.ContentHTML)
	}
	article.refreshDerived()
	return nil
}

// ---------- public SQLite ----------

func agentPublicDBPath() string {
	path := os.Getenv("BRANDING_DB")
	if path == "" {
		path = "/var/www/branding/database/database.sqlite"
	}
	return path
}

func openAgentPublicDB() (*sql.DB, error) {
	dsn := "file:" + agentPublicDBPath() + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func scanAgentArticle(row interface {
	Scan(dest ...any) error
}) (*agentArticle, error) {
	var article agentArticle
	var isPublished int
	err := row.Scan(
		&article.ID,
		&article.Title,
		&article.Slug,
		&article.Excerpt,
		&article.ContentHTML,
		&article.Category,
		&article.FeaturedImageURL,
		&isPublished,
		&article.PublishedAt,
		&article.ViewsCount,
		&article.CreatedAt,
		&article.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	article.IsPublished = isPublished != 0
	if parsed, err := time.Parse("2006-01-02 15:04:05", article.PublishedAt); err == nil {
		article.PublishedAt = parsed.UTC().Format(time.RFC3339)
	}
	article.refreshDerived()
	return &article, nil
}

const agentArticleColumns = `id,title,slug,COALESCE(excerpt,''),COALESCE(safe_content_html,content,''),COALESCE(category,''),COALESCE(featured_image,''),is_published,COALESCE(published_at,''),views_count,COALESCE(created_at,''),COALESCE(updated_at,'')`

func getPublicAgentArticle(db *sql.DB, slug string) (*agentArticle, error) {
	return scanAgentArticle(db.QueryRow(`SELECT `+agentArticleColumns+` FROM blog_posts WHERE slug=?`, slug))
}

func listPublicAgentArticles(db *sql.DB, search, status string, limit, offset int) ([]agentArticle, int, error) {
	where := []string{"1=1"}
	args := []any{}
	if search != "" {
		where = append(where, "(title LIKE ? OR excerpt LIKE ? OR category LIKE ? OR slug LIKE ?)")
		pattern := "%" + search + "%"
		args = append(args, pattern, pattern, pattern, pattern)
	}
	if status == "published" {
		where = append(where, "is_published=1")
	} else if status == "draft" {
		where = append(where, "is_published=0")
	}
	whereSQL := strings.Join(where, " AND ")
	var total int
	if err := db.QueryRow(`SELECT COUNT(*) FROM blog_posts WHERE `+whereSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := db.Query(`SELECT `+agentArticleColumns+` FROM blog_posts WHERE `+whereSQL+` ORDER BY published_at DESC, id DESC LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	articles := []agentArticle{}
	for rows.Next() {
		article, err := scanAgentArticle(rows)
		if err != nil {
			return nil, 0, err
		}
		articles = append(articles, *article)
	}
	return articles, total, rows.Err()
}

func publicArticleTimes(article *agentArticle) (publishedAt, now string) {
	parsed, err := time.Parse(time.RFC3339, article.PublishedAt)
	if err != nil {
		parsed = time.Now().UTC()
	}
	return parsed.UTC().Format("2006-01-02 15:04:05"), time.Now().UTC().Format("2006-01-02 15:04:05")
}

func insertPublicAgentArticle(db *sql.DB, article *agentArticle) error {
	publishedAt, now := publicArticleTimes(article)
	result, err := db.Exec(`INSERT INTO blog_posts
		(title,slug,excerpt,content,featured_image,category,is_published,published_at,views_count,created_at,updated_at,safe_content_html)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		article.Title, article.Slug, article.Excerpt, article.ContentHTML, article.FeaturedImageURL,
		article.Category, boolToInt(article.IsPublished), publishedAt, article.ViewsCount, now, now, article.ContentHTML)
	if err != nil {
		return err
	}
	article.ID, _ = result.LastInsertId()
	article.CreatedAt = now
	article.UpdatedAt = now
	return nil
}

func updatePublicAgentArticle(db *sql.DB, article *agentArticle) error {
	publishedAt, now := publicArticleTimes(article)
	_, err := db.Exec(`UPDATE blog_posts SET
		title=?,excerpt=?,content=?,featured_image=?,category=?,is_published=?,published_at=?,views_count=?,updated_at=?,safe_content_html=?
		WHERE slug=?`,
		article.Title, article.Excerpt, article.ContentHTML, article.FeaturedImageURL, article.Category,
		boolToInt(article.IsPublished), publishedAt, article.ViewsCount, now, article.ContentHTML, article.Slug)
	if err == nil {
		article.UpdatedAt = now
	}
	return err
}

func deletePublicAgentArticle(db *sql.DB, slug string) error {
	_, err := db.Exec(`DELETE FROM blog_posts WHERE slug=?`, slug)
	return err
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// ---------- PocketBase mirror ----------

func getPocketBaseAgentArticle(token, slug string) (*PBRecord, error) {
	list, err := pb.listRecords(token, "blog_posts", url.Values{
		"perPage": {"1"},
		"filter":  {fmt.Sprintf("slug = %q", slug)},
	})
	if err != nil {
		return nil, err
	}
	if len(list.Items) == 0 {
		return nil, sql.ErrNoRows
	}
	return &list.Items[0], nil
}

func pocketBaseArticlePayload(article *agentArticle) map[string]interface{} {
	return map[string]interface{}{
		"title":          article.Title,
		"slug":           article.Slug,
		"excerpt":        article.Excerpt,
		"content":        article.ContentHTML,
		"category":       article.Category,
		"featured_image": article.FeaturedImageURL,
		"is_published":   article.IsPublished,
		"published_at":   article.PublishedAt,
		"views_count":    article.ViewsCount,
	}
}

func articleFromPocketBase(rec *PBRecord) *agentArticle {
	article := &agentArticle{
		PocketBaseID:     rec.ID,
		Title:            rec.String("title"),
		Slug:             rec.String("slug"),
		Excerpt:          rec.String("excerpt"),
		ContentHTML:      rec.String("content"),
		Category:         rec.String("category"),
		FeaturedImageURL: rec.String("featured_image"),
		IsPublished:      rec.Bool("is_published"),
		PublishedAt:      rec.String("published_at"),
		ViewsCount:       rec.Int("views_count"),
		CreatedAt:        rec.Created,
		UpdatedAt:        rec.Updated,
	}
	article.refreshDerived()
	return article
}

var agentDualWriteMu sync.Mutex

func decodeAgentJSON(w http.ResponseWriter, r *http.Request, dest any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dest); err != nil {
		return newAgentAPIError(http.StatusBadRequest, "invalid_json", "Body JSON tidak valid atau ada field yang tidak dikenal.")
	}
	return nil
}

func applyAgentArticleInput(article *agentArticle, input agentArticleInput, creating bool) error {
	if input.Title != nil {
		article.Title = *input.Title
	}
	if input.Slug != nil && creating {
		article.Slug = strings.ToLower(strings.TrimSpace(*input.Slug))
	}
	if input.Excerpt != nil {
		article.Excerpt = *input.Excerpt
	}
	if input.Category != nil {
		article.Category = *input.Category
	}
	if input.FeaturedImageURL != nil {
		article.FeaturedImageURL = *input.FeaturedImageURL
	}
	if input.FeaturedImage != nil {
		article.FeaturedImageURL = *input.FeaturedImage
	}
	if input.ContentMarkdown != nil || input.ContentHTML != nil {
		content, err := renderAgentContent(input)
		if err != nil {
			return err
		}
		article.ContentHTML = content
	}
	if input.Status != nil {
		switch strings.ToLower(strings.TrimSpace(*input.Status)) {
		case "draft":
			article.IsPublished = false
		case "published":
			article.IsPublished = true
		default:
			return newAgentAPIError(http.StatusBadRequest, "validation_error", "status harus draft atau published.")
		}
	}
	if input.IsPublished != nil {
		article.IsPublished = *input.IsPublished
	}
	if input.PublishedAt != nil {
		parsed, err := parseAgentPublishedAt(*input.PublishedAt)
		if err != nil {
			return err
		}
		article.PublishedAt = parsed.Format(time.RFC3339)
	}
	if article.PublishedAt == "" {
		article.PublishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if creating && article.Slug == "" {
		article.Slug = slugifyAgentTitle(article.Title)
	}
	return validateAgentArticle(article)
}

func createAgentArticle(identity *agentIdentity, input agentArticleInput) (*agentArticle, error) {
	if err := requireAgentScope(identity, scopeArticlesCreate); err != nil {
		return nil, err
	}
	article := &agentArticle{Category: "Artikel"}
	explicitSlug := input.Slug != nil && strings.TrimSpace(*input.Slug) != ""
	if err := applyAgentArticleInput(article, input, true); err != nil {
		return nil, err
	}
	if article.Slug == "" {
		article.Slug = slugifyAgentTitle(article.Title)
		if err := validateAgentArticle(article); err != nil {
			return nil, err
		}
	}
	if article.IsPublished {
		if err := requireAgentScope(identity, scopeArticlesPublish); err != nil {
			return nil, err
		}
	}

	agentDualWriteMu.Lock()
	defer agentDualWriteMu.Unlock()
	db, err := openAgentPublicDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	baseSlug := article.Slug
	for attempt := 1; attempt <= 100; attempt++ {
		if attempt > 1 {
			article.Slug = fmt.Sprintf("%s-%d", baseSlug, attempt)
		}
		_, publicErr := getPublicAgentArticle(db, article.Slug)
		_, pbErr := getPocketBaseAgentArticle(identity.PBToken, article.Slug)
		publicExists := publicErr == nil
		pbExists := pbErr == nil
		if publicErr != nil && !errors.Is(publicErr, sql.ErrNoRows) {
			return nil, publicErr
		}
		if pbErr != nil && !errors.Is(pbErr, sql.ErrNoRows) {
			return nil, pbErr
		}
		if !publicExists && !pbExists {
			break
		}
		if explicitSlug {
			return nil, newAgentAPIError(http.StatusConflict, "slug_conflict", "Slug sudah dipakai artikel lain.")
		}
		if attempt == 100 {
			return nil, newAgentAPIError(http.StatusConflict, "slug_conflict", "Tidak bisa membuat slug unik dari judul artikel.")
		}
	}
	article.refreshDerived()
	if err := insertPublicAgentArticle(db, article); err != nil {
		return nil, err
	}
	rec, err := pb.createRecord(identity.PBToken, "blog_posts", pocketBaseArticlePayload(article))
	if err != nil {
		_ = deletePublicAgentArticle(db, article.Slug)
		return nil, newAgentAPIError(http.StatusBadGateway, "mirror_failed", "Artikel gagal disimpan ke dashboard PocketBase, perubahan publik dibatalkan.")
	}
	article.PocketBaseID = rec.ID
	article.refreshDerived()
	return article, nil
}

func updateAgentArticle(identity *agentIdentity, slug string, input agentArticleInput, forceStatus *bool) (*agentArticle, error) {
	if forceStatus == nil {
		if err := requireAgentScope(identity, scopeArticlesUpdate); err != nil {
			return nil, err
		}
	} else {
		if err := requireAgentScope(identity, scopeArticlesPublish); err != nil {
			return nil, err
		}
	}
	if input.Slug != nil && strings.ToLower(strings.TrimSpace(*input.Slug)) != slug {
		return nil, newAgentAPIError(http.StatusBadRequest, "validation_error", "Slug artikel tidak bisa diubah lewat Agent API.")
	}

	agentDualWriteMu.Lock()
	defer agentDualWriteMu.Unlock()
	db, err := openAgentPublicDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()

	oldPublic, publicErr := getPublicAgentArticle(db, slug)
	publicExists := publicErr == nil
	if publicErr != nil && !errors.Is(publicErr, sql.ErrNoRows) {
		return nil, publicErr
	}
	oldPB, pbErr := getPocketBaseAgentArticle(identity.PBToken, slug)
	pbExists := pbErr == nil
	if pbErr != nil && !errors.Is(pbErr, sql.ErrNoRows) {
		return nil, pbErr
	}
	if !publicExists && !pbExists {
		return nil, newAgentAPIError(http.StatusNotFound, "article_not_found", "Artikel tidak ditemukan.")
	}

	var article *agentArticle
	if publicExists {
		copyArticle := *oldPublic
		article = &copyArticle
	} else {
		article = articleFromPocketBase(oldPB)
	}
	if pbExists {
		article.PocketBaseID = oldPB.ID
	}
	wasPublished := article.IsPublished
	if err := applyAgentArticleInput(article, input, false); err != nil {
		return nil, err
	}
	if forceStatus != nil {
		article.IsPublished = *forceStatus
		if *forceStatus && !wasPublished {
			article.PublishedAt = time.Now().UTC().Format(time.RFC3339)
		}
	}
	if article.IsPublished != wasPublished {
		if err := requireAgentScope(identity, scopeArticlesPublish); err != nil {
			return nil, err
		}
	}
	article.refreshDerived()

	if publicExists {
		if err := updatePublicAgentArticle(db, article); err != nil {
			return nil, err
		}
	} else {
		if err := insertPublicAgentArticle(db, article); err != nil {
			return nil, err
		}
	}

	var rec *PBRecord
	if pbExists {
		rec, err = pb.updateRecord(identity.PBToken, "blog_posts", oldPB.ID, pocketBaseArticlePayload(article))
	} else {
		rec, err = pb.createRecord(identity.PBToken, "blog_posts", pocketBaseArticlePayload(article))
	}
	if err != nil {
		if publicExists {
			_ = updatePublicAgentArticle(db, oldPublic)
		} else {
			_ = deletePublicAgentArticle(db, slug)
		}
		return nil, newAgentAPIError(http.StatusBadGateway, "mirror_failed", "Artikel gagal disimpan ke dashboard PocketBase, perubahan publik dibatalkan.")
	}
	article.PocketBaseID = rec.ID
	article.refreshDerived()
	return article, nil
}

func deleteAgentArticle(identity *agentIdentity, slug string) error {
	if err := requireAgentScope(identity, scopeArticlesDelete); err != nil {
		return err
	}
	agentDualWriteMu.Lock()
	defer agentDualWriteMu.Unlock()
	db, err := openAgentPublicDB()
	if err != nil {
		return err
	}
	defer db.Close()
	oldPublic, publicErr := getPublicAgentArticle(db, slug)
	publicExists := publicErr == nil
	if publicErr != nil && !errors.Is(publicErr, sql.ErrNoRows) {
		return publicErr
	}
	oldPB, pbErr := getPocketBaseAgentArticle(identity.PBToken, slug)
	pbExists := pbErr == nil
	if pbErr != nil && !errors.Is(pbErr, sql.ErrNoRows) {
		return pbErr
	}
	if !publicExists && !pbExists {
		return newAgentAPIError(http.StatusNotFound, "article_not_found", "Artikel tidak ditemukan.")
	}
	if publicExists {
		if err := deletePublicAgentArticle(db, slug); err != nil {
			return err
		}
	}
	if pbExists {
		if err := pb.deleteRecord(identity.PBToken, "blog_posts", oldPB.ID); err != nil {
			if publicExists {
				_ = insertPublicAgentArticle(db, oldPublic)
			}
			return newAgentAPIError(http.StatusBadGateway, "mirror_failed", "Artikel gagal dihapus dari dashboard PocketBase, penghapusan publik dibatalkan.")
		}
	}
	return nil
}

func getAgentArticle(identity *agentIdentity, slug string) (*agentArticle, error) {
	if err := requireAgentScope(identity, scopeArticlesRead); err != nil {
		return nil, err
	}
	db, err := openAgentPublicDB()
	if err != nil {
		return nil, err
	}
	defer db.Close()
	article, err := getPublicAgentArticle(db, slug)
	if err == nil {
		if rec, pbErr := getPocketBaseAgentArticle(identity.PBToken, slug); pbErr == nil {
			article.PocketBaseID = rec.ID
		}
		return article, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	rec, pbErr := getPocketBaseAgentArticle(identity.PBToken, slug)
	if pbErr != nil {
		if errors.Is(pbErr, sql.ErrNoRows) {
			return nil, newAgentAPIError(http.StatusNotFound, "article_not_found", "Artikel tidak ditemukan.")
		}
		return nil, pbErr
	}
	return articleFromPocketBase(rec), nil
}

// ---------- media ----------

func uploadAgentMedia(identity *agentIdentity, w http.ResponseWriter, r *http.Request) (map[string]any, error) {
	if err := requireAgentScope(identity, scopeMediaUpload); err != nil {
		return nil, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, 6*1024*1024)
	if err := r.ParseMultipartForm(6 * 1024 * 1024); err != nil {
		return nil, newAgentAPIError(http.StatusBadRequest, "validation_error", "Upload harus multipart/form-data dengan field file, maksimal 5 MB.")
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		return nil, newAgentAPIError(http.StatusBadRequest, "validation_error", "Field file wajib diisi.")
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, 5*1024*1024+1))
	if err != nil {
		return nil, err
	}
	if len(content) > 5*1024*1024 {
		return nil, newAgentAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "Gambar maksimal 5 MB.")
	}
	contentType := http.DetectContentType(content)
	extByType := map[string]string{
		"image/jpeg": ".jpg",
		"image/png":  ".png",
		"image/gif":  ".gif",
		"image/webp": ".webp",
	}
	ext, ok := extByType[contentType]
	if !ok {
		return nil, newAgentAPIError(http.StatusBadRequest, "validation_error", "File harus gambar JPG, PNG, GIF, atau WebP.")
	}
	sum := sha256.Sum256(content)
	now := time.Now().UTC()
	relative := filepath.Join("agent-uploads", now.Format("2006"), now.Format("01"), hex.EncodeToString(sum[:])+ext)
	publicRoot := os.Getenv("WEB_PUBLIC")
	if publicRoot == "" {
		publicRoot = "/var/www/branding/public"
	}
	destination := filepath.Join(publicRoot, "storage", relative)
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return nil, err
	}
	if _, err := os.Stat(destination); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(destination, content, 0o644); err != nil {
			return nil, err
		}
	}
	urlPath := "/storage/" + filepath.ToSlash(relative)
	return map[string]any{
		"url":          "https://info.kgwilly.my.id" + urlPath,
		"path":         urlPath,
		"filename":     header.Filename,
		"content_type": contentType,
		"size":         len(content),
	}, nil
}

// ---------- HTTP handler ----------

func agentAPIDocs(identity *agentIdentity) map[string]any {
	return map[string]any{
		"name":    "KANG WILLY Agent API",
		"version": "v1",
		"auth": map[string]any{
			"type":               "bearer_api_key",
			"header":             "Authorization: Bearer kw_agent_<prefix>_<secret>",
			"alternative_header": "X-API-Key: kw_agent_<prefix>_<secret>",
		},
		"agent": map[string]any{
			"name":       identity.Name,
			"prefix":     identity.Prefix,
			"scopes":     identity.scopeList(),
			"expires_at": identity.ExpiresAt,
		},
		"endpoints": []map[string]any{
			{"method": "GET", "path": "/api/agent/v1/me", "scope": "any valid key"},
			{"method": "GET", "path": "/api/agent/v1/articles?search=&status=draft|published&limit=20&offset=0", "scope": scopeArticlesRead},
			{"method": "GET", "path": "/api/agent/v1/articles/{slug}", "scope": scopeArticlesRead},
			{"method": "POST", "path": "/api/agent/v1/articles", "scope": scopeArticlesCreate + " (+ " + scopeArticlesPublish + " bila status published)"},
			{"method": "PATCH", "path": "/api/agent/v1/articles/{slug}", "scope": scopeArticlesUpdate},
			{"method": "POST", "path": "/api/agent/v1/articles/{slug}/publish", "scope": scopeArticlesPublish},
			{"method": "POST", "path": "/api/agent/v1/articles/{slug}/unpublish", "scope": scopeArticlesPublish},
			{"method": "DELETE", "path": "/api/agent/v1/articles/{slug}", "scope": scopeArticlesDelete},
			{"method": "POST", "path": "/api/agent/v1/media", "scope": scopeMediaUpload, "body": "multipart/form-data field file, JPG/PNG/GIF/WebP maksimal 5 MB"},
		},
		"article_fields": map[string]any{
			"title":              "string, wajib saat create",
			"slug":               "string, opsional saat create; otomatis dari title bila kosong; tidak bisa diubah",
			"excerpt":            "string, opsional; otomatis dari isi bila kosong",
			"category":           "string, opsional",
			"featured_image_url": "string, URL http/https atau path /storage/... hasil upload media",
			"content_markdown":   "string, pilih ini atau content_html",
			"content_html":       "string, akan disanitasi",
			"status":             "draft atau published",
			"published_at":       "RFC3339, opsional",
		},
		"example_create_draft": map[string]any{
			"title":            "Judul Artikel",
			"category":         "Teknologi",
			"content_markdown": "# Judul\n\nIsi artikel...",
			"status":           "draft",
		},
	}
}

func agentAPIHandler(w http.ResponseWriter, r *http.Request) {
	identity, err := authenticateAgent(r)
	if err != nil {
		writeAgentError(w, err)
		return
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/agent/v1"), "/")
	parts := []string{}
	if path != "" {
		parts = strings.Split(path, "/")
	}

	switch {
	case len(parts) == 1 && parts[0] == "me" && r.Method == http.MethodGet:
		writeAgentJSON(w, http.StatusOK, map[string]any{
			"name": identity.Name, "prefix": identity.Prefix, "scopes": identity.scopeList(), "expires_at": identity.ExpiresAt,
		})
	case len(parts) == 1 && parts[0] == "docs" && r.Method == http.MethodGet:
		if err := requireAgentScope(identity, scopeArticlesRead); err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, agentAPIDocs(identity))
	case len(parts) == 1 && parts[0] == "media" && r.Method == http.MethodPost:
		result, err := uploadAgentMedia(identity, w, r)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusCreated, result)
	case len(parts) == 1 && parts[0] == "articles" && r.Method == http.MethodGet:
		if err := requireAgentScope(identity, scopeArticlesRead); err != nil {
			writeAgentError(w, err)
			return
		}
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 20
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if offset < 0 {
			offset = 0
		}
		db, err := openAgentPublicDB()
		if err != nil {
			writeAgentError(w, err)
			return
		}
		defer db.Close()
		articles, total, err := listPublicAgentArticles(db, strings.TrimSpace(r.URL.Query().Get("search")), strings.ToLower(r.URL.Query().Get("status")), limit, offset)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		for i := range articles {
			articles[i].ContentHTML = ""
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{"items": articles, "total": total, "limit": limit, "offset": offset})
	case len(parts) == 1 && parts[0] == "articles" && r.Method == http.MethodPost:
		var input agentArticleInput
		if err := decodeAgentJSON(w, r, &input); err != nil {
			writeAgentError(w, err)
			return
		}
		article, err := createAgentArticle(identity, input)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusCreated, article)
	case len(parts) == 2 && parts[0] == "articles" && r.Method == http.MethodGet:
		article, err := getAgentArticle(identity, parts[1])
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, article)
	case len(parts) == 2 && parts[0] == "articles" && r.Method == http.MethodPatch:
		var input agentArticleInput
		if err := decodeAgentJSON(w, r, &input); err != nil {
			writeAgentError(w, err)
			return
		}
		article, err := updateAgentArticle(identity, parts[1], input, nil)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, article)
	case len(parts) == 2 && parts[0] == "articles" && r.Method == http.MethodDelete:
		if err := deleteAgentArticle(identity, parts[1]); err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, map[string]any{"deleted": true, "slug": parts[1]})
	case len(parts) == 3 && parts[0] == "articles" && (parts[2] == "publish" || parts[2] == "unpublish") && r.Method == http.MethodPost:
		publish := parts[2] == "publish"
		article, err := updateAgentArticle(identity, parts[1], agentArticleInput{}, &publish)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeAgentJSON(w, http.StatusOK, article)
	default:
		writeAgentError(w, newAgentAPIError(http.StatusNotFound, "not_found", "Endpoint Agent API tidak ditemukan."))
	}
}
