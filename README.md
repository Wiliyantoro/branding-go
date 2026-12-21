# branding-go

Migrasi https://info.kgwilly.my.id (Laravel 13 / PHP 8.4 / SQLite / Filament) ke Go.
Production BELUM disentuh — Laravel masih jalan di `/var/www/branding`.

## Stack sekarang (audit 21 Des 2026)
- routes/web.php 20 baris, 6 blade, SQLite 16 tabel (blog_posts, settings, portfolios, services, testimonials, users, activity_log...)
- Filament admin = blokir utama (CRUD setting/post/portfolio)
- Frontend: Vite `/build/assets/*` hashed + `/storage` uploads + FontAwesome subset lokal `/css/fa-subset.css`
- Nginx vhost `info.kgwilly.my.id` satu file; Cloudflare di depan

## Fase rencana
0. Audit dump route+blade+Filament resource ke JSON
1. Sidecar Go `/api/*` baca SQLite langsung (modernc.org/sqlite), Laravel tetap depan
2. Frontend Go net/http + templ/HTMX, asset existing
3. Admin: PocketBase (Go-based) atau hybrid Laravel `/admin` terpisah — keputusan terbuka
4. Cutover nginx repoint + CF purge + rollback plan
5. Matikan PHP-FPM vhost

Detail lengkap ada di chat session Jarvis (DM Kang Willy).
