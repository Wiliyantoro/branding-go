package store

import (
	"database/sql"
	"os"
	"strconv"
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

func OpenDB() (*sql.DB, error) { return openDB() }

func Posts(db *sql.DB, search string) ([]BlogPost, error) { return postsQuery(db, search) }

func PostBySlug(db *sql.DB, slug string) (BlogPost, error) {
	var b BlogPost
	err := db.QueryRow(`SELECT id,title,slug,COALESCE(excerpt,''),category,COALESCE(featured_image,''),published_at,views_count,COALESCE(safe_content_html,''),COALESCE(content,'')
		FROM blog_posts WHERE slug=? AND is_published=1`, slug).
		Scan(&b.ID, &b.Title, &b.Slug, &b.Excerpt, &b.Category, &b.FeaturedImage, &b.PublishedAt, &b.ViewsCount, &b.SafeHTML, &b.Content)
	return b, err
}

type PortfolioRow struct {
	ID, SortOrder, IsFeatured        int
	Title, Category, Description    string
	Image, TechStack, URL, ImageURL string
}
type ServiceRow struct {
	ID, SortOrder       int
	Icon, Title         string
	Description         string
	Price               int64
	PriceLabel          string
	PriceFormatted      string
	IsPublished         int
}
type TestimonialRow struct {
	ID, SortOrder, Rating int
	ClientName, ClientTitle, ClientCompany string
	ClientAvatar, ClientAvatarURL string
	Content string
	Stars []bool
}
type HomePostRow struct {
	ID, ViewsCount int
	Title, Slug, Excerpt, Category string
	FeaturedImage, FeaturedImageURL string
	PublishedAt string
	PublishedAtShort string
}

func Portfolios(db *sql.DB) ([]PortfolioRow, error) {
	rows, err := db.Query(`SELECT id,COALESCE(title,''),COALESCE(category,''),COALESCE(description,''),COALESCE(image,''),COALESCE(tech_stack,''),COALESCE(url,''),sort_order FROM portfolios WHERE is_published=1 ORDER BY sort_order ASC LIMIT 6`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []PortfolioRow
	for rows.Next() {
		var r PortfolioRow
		if err := rows.Scan(&r.ID,&r.Title,&r.Category,&r.Description,&r.Image,&r.TechStack,&r.URL,&r.SortOrder); err != nil { return nil, err }
		r.ImageURL = MediaURL(r.Image)
		out = append(out, r)
	}
	return out, rows.Err()
}
func Services(db *sql.DB) ([]ServiceRow, error) {
	rows, err := db.Query(`SELECT id,COALESCE(icon,''),COALESCE(title,''),COALESCE(description,''),COALESCE(price,0),COALESCE(price_label,''),sort_order FROM services WHERE is_published=1 ORDER BY sort_order ASC`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []ServiceRow
	for rows.Next() {
		var r ServiceRow
		if err := rows.Scan(&r.ID,&r.Icon,&r.Title,&r.Description,&r.Price,&r.PriceLabel,&r.SortOrder); err != nil { return nil, err }
		r.PriceFormatted = RupiahID(r.Price)
		out = append(out, r)
	}
	return out, rows.Err()
}
func Testimonials(db *sql.DB) ([]TestimonialRow, error) {
	rows, err := db.Query(`SELECT id,COALESCE(client_name,''),COALESCE(client_title,''),COALESCE(client_company,''),COALESCE(client_avatar,''),COALESCE(content,''),COALESCE(rating,0),sort_order FROM testimonials WHERE is_published=1 ORDER BY sort_order ASC`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []TestimonialRow
	for rows.Next() {
		var r TestimonialRow
		if err := rows.Scan(&r.ID,&r.ClientName,&r.ClientTitle,&r.ClientCompany,&r.ClientAvatar,&r.Content,&r.Rating,&r.SortOrder); err != nil { return nil, err }
		r.ClientAvatarURL = MediaURL(r.ClientAvatar)
		r.Stars = make([]bool,5)
		for i:=0;i<5;i++ { r.Stars[i] = i < r.Rating }
		out = append(out, r)
	}
	return out, rows.Err()
}
func HomePosts(db *sql.DB) ([]HomePostRow, error) {
	rows, err := db.Query(`SELECT id,title,slug,COALESCE(excerpt,''),category,COALESCE(featured_image,''),published_at,views_count FROM blog_posts WHERE is_published=1 ORDER BY published_at DESC LIMIT 3`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []HomePostRow
	for rows.Next() {
		var r HomePostRow
		if err := rows.Scan(&r.ID,&r.Title,&r.Slug,&r.Excerpt,&r.Category,&r.FeaturedImage,&r.PublishedAt,&r.ViewsCount); err != nil { return nil, err }
		r.FeaturedImageURL = MediaURL(r.FeaturedImage)
		r.PublishedAtShort = ShortDate(r.PublishedAt)
		out = append(out, r)
	}
	return out, rows.Err()
}
func MediaURL(v string) string {
	if v=="" { return "" }
	if len(v)>=2 && (v[:5]=="http:"||v[:6]=="https:"||v[:2]=="//"||v[0]=='/') { return v }
	return "/storage/"+v
}
func RupiahID(v int64) string {
	s := strconv.FormatInt(v, 10)
	var groups []string
	for len(s) > 3 {
		groups = append([]string{s[len(s)-3:]}, groups...)
		s = s[:len(s)-3]
	}
	groups = append([]string{s}, groups...)
	return strings.Join(groups, ".")
}
func ShortDate(iso string) string {
	if len(iso)<10 { return iso }
	y:=iso[:4]; m:=iso[5:7]; d:=iso[8:10]
	months:=map[string]string{"01":"Jan","02":"Feb","03":"Mar","04":"Apr","05":"Mei","06":"Jun","07":"Jul","08":"Agu","09":"Sep","10":"Okt","11":"Nov","12":"Des"}
	return d+" "+months[m]+" "+y
}

type BlogListRow struct {
	ID, ViewsCount int
	Title, Slug, Excerpt, Category string
	FeaturedImage, FeaturedImageURL string
	PublishedAt string
	PublishedAtShort string
}
func BlogList(db *sql.DB, search string) ([]BlogListRow, error) {
	q := `SELECT id,title,slug,COALESCE(excerpt,''),COALESCE(category,''),COALESCE(featured_image,''),published_at,views_count FROM blog_posts WHERE is_published=1`
	var args []any
	if search != "" {
		q += ` AND (title LIKE ? OR excerpt LIKE ? OR category LIKE ?)`
		p := "%" + search + "%"
		args = append(args, p, p, p)
	}
	q += ` ORDER BY published_at DESC`
	rows, err := db.Query(q, args...)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []BlogListRow
	for rows.Next() {
		var r BlogListRow
		if err := rows.Scan(&r.ID,&r.Title,&r.Slug,&r.Excerpt,&r.Category,&r.FeaturedImage,&r.PublishedAt,&r.ViewsCount); err != nil { return nil, err }
		r.FeaturedImageURL = MediaURL(r.FeaturedImage)
		r.PublishedAtShort = ShortDate(r.PublishedAt)
		out = append(out, r)
	}
	return out, rows.Err()
}
type SitemapRow struct {
	Slug, Lastmod, Image string
}
func BlogSitemap(db *sql.DB) ([]SitemapRow, error) {
	rows, err := db.Query(`SELECT slug,COALESCE(updated_at,''),COALESCE(featured_image,'') FROM blog_posts WHERE is_published=1 ORDER BY updated_at DESC`)
	if err != nil { return nil, err }
	defer rows.Close()
	var out []SitemapRow
	for rows.Next() {
		var r SitemapRow
		if err := rows.Scan(&r.Slug,&r.Lastmod,&r.Image); err != nil { return nil, err }
		r.Lastmod = atomDate(r.Lastmod)
		r.Image = absMedia(r.Image)
		out = append(out, r)
	}
	return out, rows.Err()
}
func atomDate(v string) string {
	if len(v) < 19 { return v }
	t := v[:10] + "T" + v[11:19] + "+00:00"
	return t
}
func absMedia(v string) string {
	if v == "" { return "" }
	if strings.HasPrefix(v, "/storage/") { return "https://info.kgwilly.my.id" + v }
	if strings.HasPrefix(v, "http") { return v }
	if strings.HasPrefix(v, "//") { return "https:" + v }
	return "https://info.kgwilly.my.id/storage/" + v
}
func SiteSettings(db *sql.DB) (Settings, error) {
	var s Settings
	err := db.QueryRow(`SELECT COALESCE(MAX(CASE WHEN key='site_name' THEN value END),''),
		COALESCE(MAX(CASE WHEN key='site_tagline' THEN value END),''),
		COALESCE(MAX(CASE WHEN key='email' THEN value END),'') FROM settings`).
		Scan(&s.SiteName, &s.SiteTagline, &s.Email)
	return s, err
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

