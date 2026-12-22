package main

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"html/template"
	"log"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Wiliyantoro/branding-go/internal/store"
)

type SocialLink struct {
	Key, URL, Icon, Class string
}

type Page struct {
	Title, Description, MetaKeywords, URL        string
	ViteCSS, ViteJS                               string
	FaviconURL, FaviconVersion, OGImage, OGType   string
	SiteName, SiteTagline, SiteDescription        string
	SiteEmail, SiteLocation                       string
	Year                                          int
	SocialLinks, ContactSocials                   []SocialLink
	OrgLDJS, ArticleLDJS                          template.JS
	Portfolios                                    []store.PortfolioRow
	Services                                      []store.ServiceRow
	Testimonials                                  []store.TestimonialRow
	Posts                                         []store.HomePostRow
	BlogList                                      []store.BlogListRow
	ContentSafe                                   template.HTML
	PublishedAtShort                              string
	TechStack                                     []string
	Status                                        string
	OldName, OldEmail, OldSubject, OldMessage     string
	Errors                                        map[string]string
	CSRFToken                                     string
	RecaptchaKey                                  string
	Query                                         string
	PostsAll                                      []store.BlogPost
	Post                                          store.BlogPost
	Category                                      string
	FeaturedImageURL                              string
	ViewsCount                                    int
	Slug                                          string
	ShareURL                                      string
	Excerpt                                       string
}

func limit(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func substr(s string, start, n int) string {
	r := []rune(s)
	if start >= len(r) {
		return ""
	}
	e := start + n
	if e > len(r) {
		e = len(r)
	}
	return string(r[start:e])
}

func upper2(s string) string {
	r := []rune(s)
	if len(r) < 2 {
		return strings.ToUpper(s)
	}
	return strings.ToUpper(string(r[:2]))
}

func assetManifest() (css, js string) {
	css, js = "/build/assets/app-BCWmhc6G.css", "/build/assets/app-IQmuIcGl.js"
	if b, err := os.ReadFile("/var/www/branding/public/build/manifest.json"); err == nil {
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			if e, ok := m["resources/css/app.css"].(map[string]any); ok {
				if f, ok := e["file"].(string); ok {
					css = "/build/" + f
				}
			}
			if e, ok := m["resources/js/app.js"].(map[string]any); ok {
				if f, ok := e["file"].(string); ok {
					js = "/build/" + f
				}
			}
		}
	}
	return css, js
}

func favVersion() string {
	k := os.Getenv("APP_KEY")
	if k == "" {
		return "static"
	}
	h := sha256.Sum256([]byte(k))
	return hex.EncodeToString(h[:])[:8]
}

func orgLD(s store.Settings, favicon string) template.JS {
	type cp struct {
		Type, Email, ContactType string
		AvailableLanguage       []string
	}
	type org struct {
		Context    string   `json:"@context"`
		Type       string   `json:"@type"`
		Name       string   `json:"name"`
		URL        string   `json:"url"`
		SameAs     []string `json:"sameAs,omitempty"`
		Logo       string   `json:"logo"`
		ContactPnt *cp      `json:"contactPoint,omitempty"`
	}
	o := org{Context: "https://schema.org", Type: "Organization", Name: s.SiteName, URL: "https://info.kgwilly.my.id", Logo: favicon}
	if s.Email != "" {
		o.ContactPnt = &cp{Type: "ContactPoint", Email: s.Email, ContactType: "sales", AvailableLanguage: []string{"Indonesian", "English"}}
	}
	b, _ := json.Marshal(o)
	return template.JS(b)
}

func basePage(sett store.Settings, r *http.Request, css, js string) Page {
	return Page{
		SiteName: sett.SiteName, SiteTagline: sett.SiteTagline,
		SiteDescription: "Web Developer | Building digital experiences with passion and precision.",
		SiteEmail: sett.Email,
		URL: "https://info.kgwilly.my.id" + r.URL.Path,
		ViteCSS: css, ViteJS: js,
		FaviconURL: "/favicon.ico", FaviconVersion: "/favicon.ico?v=" + favVersion(),
		OGImage: "https://info.kgwilly.my.id/og-image.jpg", OGType: "website",
		Year: time.Now().Year(),
		OrgLDJS: orgLD(sett, "/favicon.ico"),
		SocialLinks: []SocialLink{}, ContactSocials: []SocialLink{},
		RecaptchaKey: os.Getenv("RECAPTCHA_SITE_KEY"),
	}
}

func render(w http.ResponseWriter, ts *template.Template, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ts.ExecuteTemplate(w, "base", data); err != nil {
		log.Println("render:", err)
	}
}

func sanitizeHTML(s string) string {
	if s == "" {
		return ""
	}
	repl := strings.NewReplacer("<script", "&lt;script", "</script", "&lt;/script", "onerror=", "data-onerror=", "onload=", "data-onload=", "onclick=", "data-onclick=")
	return repl.Replace(s)
}

func articleLD(b store.BlogPost, sett store.Settings) template.JS {
	type art struct {
		Context string `json:"@context"`
		Type string `json:"@type"`
		Headline string `json:"headline"`
		Description string `json:"description"`
		Image string `json:"image,omitempty"`
		Author map[string]string `json:"author"`
		Publisher map[string]any `json:"publisher"`
	}
	a := art{Context: "https://schema.org", Type: "Article", Headline: b.Title, Description: b.Excerpt,
		Author: map[string]string{"@type": "Person", "name": sett.SiteName},
		Publisher: map[string]any{"@type": "Organization", "name": sett.SiteName, "logo": map[string]string{"@type": "ImageObject", "url": "/favicon.ico"}}}
	if b.FeaturedImage != "" {
		a.Image = store.MediaURL(b.FeaturedImage)
	}
	j, _ := json.Marshal(a)
	return template.JS(j)
}

type contactLimiter struct {
	counts map[string][]int64
}
var limiter = &contactLimiter{counts: map[string][]int64{}}

func contactHandler(w http.ResponseWriter, r *http.Request, db *sql.DB, tsHome *template.Template, css, js string) {
	ip := r.RemoteAddr
	now := time.Now().Unix()
	limiter.counts[ip] = append(limiter.counts[ip], now)
	var recent []int64
	for _, t := range limiter.counts[ip] {
		if now-t < 60 {
			recent = append(recent, t)
		}
	}
	limiter.counts[ip] = recent
	if len(recent) > 5 {
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := r.PostFormValue("name")
	email := r.PostFormValue("email")
	subject := r.PostFormValue("subject")
	message := r.PostFormValue("message")
	token := r.PostFormValue("g_recaptcha_response")
	errs := map[string]string{}
	if name == "" || len(name) > 100 {
		errs["name"] = "Kolom ini diperlukan."
	}
	if email == "" || len(email) > 255 || !strings.Contains(email, "@") {
		errs["email"] = "Kolom ini diperlukan."
	}
	if subject == "" || len(subject) > 150 {
		errs["subject"] = "Kolom ini diperlukan."
	}
	if message == "" || len(message) > 5000 {
		errs["message"] = "Kolom ini diperlukan."
	}
	if len(errs) > 0 {
		p := homePageData(r, css, js, db)
		p.OldName = name
		p.OldEmail = email
		p.OldSubject = subject
		p.OldMessage = message
		p.Errors = errs
		render(w, tsHome, p)
		return
	}
	secret := os.Getenv("RECAPTCHA_SECRET_KEY")
	if secret != "" {
		ok := verifyRecaptcha(token, secret)
		if !ok {
			errs["g_recaptcha_response"] = "Terima kasih atas verifikasi keamanan."
			p := homePageData(r, css, js, db)
			p.OldName = name
			p.OldEmail = email
			p.OldSubject = subject
			p.OldMessage = message
			p.Errors = errs
			render(w, tsHome, p)
			return
		}
	}
	sendContactMail(name, email, subject, message)
	p := homePageData(r, css, js, db)
	p.Status = "Pesan terkirim. Terima kasih!"
	render(w, tsHome, p)
}

func verifyRecaptcha(token, secret string) bool {
	if token == "" {
		return false
	}
	resp, err := http.PostForm("https://www.google.com/recaptcha/api/siteverify", url.Values{"secret": {secret}, "response": {token}})
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var out struct {
		Success bool    `json:"success"`
		Action  string  `json:"action"`
		Score   float64 `json:"score"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil {
		return false
	}
	return out.Success && out.Action == "contact" && out.Score >= 0.5
}

func sendContactMail(name, email, subject, message string) {
	host := os.Getenv("MAIL_HOST")
	port := os.Getenv("MAIL_PORT")
	user := os.Getenv("MAIL_USERNAME")
	pass := os.Getenv("MAIL_PASSWORD")
	from := os.Getenv("MAIL_FROM_ADDRESS")
	to := os.Getenv("MAIL_TO")
	if host == "" || from == "" {
		log.Println("mail not configured; contact logged")
		return
	}
	addr := host + ":" + port
	auth := smtp.PlainAuth("", user, pass, host)
	body := "To: " + to + "\r\nSubject: [Kontak] " + subject + "\r\nReply-To: " + email + "\r\n\r\n" + message
	if err := smtp.SendMail(addr, auth, from, []string{to}, []byte(body)); err != nil {
		log.Println("mail:", err)
	}
}

func homePageData(r *http.Request, css, js string, db *sql.DB) Page {
	sett, _ := store.SiteSettings(db)
	pf, _ := store.Portfolios(db)
	sv, _ := store.Services(db)
	tm, _ := store.Testimonials(db)
	hp, _ := store.HomePosts(db)
	p := basePage(sett, r, css, js)
	p.Title = sett.SiteName + " - " + sett.SiteTagline + " | Personal Branding"
	p.Description = "Web Developer | Building digital experiences with passion and precision."
	p.Portfolios = pf
	p.Services = sv
	p.Testimonials = tm
	p.Posts = hp
	p.TechStack = []string{"PHP", "Laravel", "JavaScript", "Vue.js", "React", "Node.js", "MySQL", "PostgreSQL", "Git", "Docker", "Tailwind CSS", "REST API"}
	return p
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("X-XSS-Protection", "1; mode=block")
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' https://www.google.com https://www.gstatic.com https://static.cloudflareinsights.com; style-src 'self' 'unsafe-inline' https://cdnjs.cloudflare.com; font-src 'self' https://cdnjs.cloudflare.com; img-src 'self' data: https:; connect-src 'self' https://www.google.com https://cloudflareinsights.com; frame-src https://www.google.com; object-src 'none'; base-uri 'self'; form-action 'self';")
		next.ServeHTTP(w, r)
	})
}

var templateFuncs = template.FuncMap{
	"limit":      limit,
	"rupiah":     store.RupiahID,
	"substr":     substr,
	"upper2":     upper2,
	"trim":       strings.TrimSpace,
	"upper":      strings.ToUpper,
	"ucfirst":    func(s string) string { return strings.ToUpper(s[:1]) + s[1:] },
	"year":       func() int { return time.Now().Year() },
	"Seq":        func(n int) []int { s := make([]int, n); for i := range s { s[i] = i }; return s },
	"splitComma": func(s string) []string { return strings.Split(s, ",") },
	"errField":   func(m map[string]string, k string) string { return m[k] },
	"urlenc":     url.QueryEscape,
}

func main() {
	db, err := store.OpenDB()
	if err != nil {
		log.Fatal("db: ", err)
	}
	css, js := assetManifest()
	funcs := templateFuncs
	tsHome := template.Must(template.New("base").Funcs(funcs).ParseFiles("web/templates/base.tmpl", "web/templates/home.tmpl"))
	tsBlog := template.Must(template.New("base").Funcs(funcs).ParseFiles("web/templates/base.tmpl", "web/templates/blog_index.tmpl"))
	tsShow := template.Must(template.New("base").Funcs(funcs).ParseFiles("web/templates/base.tmpl", "web/templates/blog_show.tmpl"))
	mux := http.NewServeMux()
	mux.HandleFunc("/blog", func(w http.ResponseWriter, r *http.Request) {
		sett, _ := store.SiteSettings(db)
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		rows, err := store.BlogList(db, q)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		p := basePage(sett, r, css, js)
		p.Title = sett.SiteName + " - Blog"
		p.Description = "Blog KANG WILLY"
		p.BlogList = rows
		p.Query = q
		render(w, tsBlog, p)
	})
	mux.HandleFunc("/blog/", func(w http.ResponseWriter, r *http.Request) {
		slug := strings.TrimPrefix(r.URL.Path, "/blog/")
		if slug == "" || strings.Contains(slug, "/") {
			http.NotFound(w, r)
			return
		}
		b, err := store.PostBySlug(db, slug)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		sett, _ := store.SiteSettings(db)
		p := basePage(sett, r, css, js)
		p.Title = b.Title
		p.Description = b.Excerpt
		p.OGType = "article"
		p.Post = b
		p.Category = b.Category
		p.FeaturedImageURL = store.MediaURL(b.FeaturedImage)
		p.ViewsCount = b.ViewsCount
		p.Slug = b.Slug
		p.ShareURL = "https://info.kgwilly.my.id/blog/" + b.Slug
		p.Excerpt = b.Excerpt
		src := b.SafeHTML
		if src == "" {
			src = b.Content
		}
		p.ContentSafe = template.HTML(sanitizeHTML(src))
		p.PublishedAtShort = store.ShortDate(b.PublishedAt)
		p.ArticleLDJS = articleLD(b, sett)
		render(w, tsShow, p)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		p := homePageData(r, css, js, db)
		render(w, tsHome, p)
	})
	mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, r *http.Request) {
		rows, err := store.BlogSitemap(db)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		type viewRow struct {
			Slug             string
			Lastmod          template.HTML
			Image            string
		}
		var view []viewRow
		for _, r := range rows {
			view = append(view, viewRow{Slug: r.Slug, Lastmod: template.HTML(r.Lastmod), Image: r.Image})
		}
		ts := template.Must(template.New("sitemap").ParseFiles("web/templates/sitemap.tmpl"))
		w.Header().Set("Content-Type", "application/xml")
		if err := ts.ExecuteTemplate(w, "sitemap", map[string]any{"Rows": view}); err != nil {
			log.Println("sitemap:", err)
		}
	})
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		body := "User-agent: *\nDisallow: /admin\nDisallow: /api/agent/\n\nSitemap: https://info.kgwilly.my.id/sitemap.xml\n"
		w.Write([]byte(body))
	})
	mux.HandleFunc("/admin/login", adminLoginHandler)
	mux.HandleFunc("/admin/logout", adminLogoutHandler)
	mux.HandleFunc("/admin/", adminRouter)
	mux.HandleFunc("/api/agent/v1/", agentAPIHandler)
	mux.HandleFunc("/contact", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		contactHandler(w, r, db, tsHome, css, js)
	})
	pub := os.Getenv("WEB_PUBLIC")
	if pub == "" {
		pub = "/var/www/branding/public"
	}
	mux.Handle("/build/", http.StripPrefix("/build/", http.FileServer(http.Dir(pub+"/build"))))
	mux.Handle("/storage/", http.StripPrefix("/storage/", http.FileServer(http.Dir(pub+"/storage"))))
	mux.Handle("/css/", http.StripPrefix("/css/", http.FileServer(http.Dir(pub+"/css"))))
	mux.Handle("/fonts/", http.StripPrefix("/fonts/", http.FileServer(http.Dir(pub+"/fonts"))))
	mux.Handle("/og-image.jpg", http.FileServer(http.Dir(pub)))
	mux.Handle("/favicon.ico", http.FileServer(http.Dir(pub)))
	port := os.Getenv("WEB_PORT")
	if port == "" {
		port = "8082"
	}
	log.Println("web on :" + port)
	h := securityHeaders(mux)
	log.Fatal(http.ListenAndServe(":"+port, h))
}
