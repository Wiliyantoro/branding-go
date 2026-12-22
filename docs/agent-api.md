# KANG WILLY Agent API

API key dibuat dari dashboard `https://kelola-info.kgwilly.my.id/admin/api_keys`.
Satu key untuk satu agent. Key lengkap hanya ditampilkan sekali saat dibuat.

Base URL:

```text
https://info.kgwilly.my.id/api/agent/v1
```

Autentikasi:

```http
Authorization: Bearer kw_agent_<prefix>_<secret>
```

Alternatif: `X-API-Key: kw_agent_<prefix>_<secret>`.

## Scope

- `articles:read` — baca daftar/detail artikel, termasuk draft.
- `articles:create` — buat artikel.
- `articles:update` — edit artikel.
- `articles:publish` — publish dan unpublish.
- `articles:delete` — hapus permanen.
- `media:upload` — upload gambar JPG/PNG/GIF/WebP maksimal 5 MB.

## Endpoint

| Method | Path | Scope |
| --- | --- | --- |
| GET | `/me` | key valid |
| GET | `/docs` | `articles:read` |
| GET | `/articles?search=&status=draft\|published&limit=20&offset=0` | `articles:read` |
| GET | `/articles/{slug}` | `articles:read` |
| POST | `/articles` | `articles:create` |
| PATCH | `/articles/{slug}` | `articles:update` |
| POST | `/articles/{slug}/publish` | `articles:publish` |
| POST | `/articles/{slug}/unpublish` | `articles:publish` |
| DELETE | `/articles/{slug}` | `articles:delete` |
| POST | `/media` | `media:upload` |

Artikel ditulis ke dashboard PocketBase dan database situs publik sekaligus.
Draft terlihat di dashboard; artikel `published` langsung tampil di situs.

## Buat draft dari Markdown

```bash
curl -X POST https://info.kgwilly.my.id/api/agent/v1/articles \
  -H "Authorization: Bearer $AGENT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "title": "Judul Artikel",
    "category": "Teknologi",
    "excerpt": "Ringkasan singkat artikel.",
    "content_markdown": "# Judul Artikel\n\nIsi artikel dalam Markdown...",
    "status": "draft"
  }'
```

Field artikel:

- `title` — wajib saat create, maksimal 200 karakter.
- `slug` — opsional saat create; otomatis dari title bila kosong; tidak bisa diubah.
- `excerpt` — opsional; otomatis dari isi bila kosong.
- `category` — opsional.
- `featured_image_url` — URL http/https atau path `/storage/...` hasil upload media.
- `content_markdown` atau `content_html` — pilih salah satu. HTML dan hasil Markdown disanitasi.
- `status` — `draft` atau `published`. Published butuh scope `articles:publish`.
- `published_at` — opsional, format RFC3339.

## Publish dan edit

```bash
curl -X POST https://info.kgwilly.my.id/api/agent/v1/articles/judul-artikel/publish \
  -H "Authorization: Bearer $AGENT_API_KEY"

curl -X PATCH https://info.kgwilly.my.id/api/agent/v1/articles/judul-artikel \
  -H "Authorization: Bearer $AGENT_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"excerpt":"Ringkasan baru.","content_markdown":"# Judul Artikel\n\nIsi revisi..."}'
```

## Upload gambar

```bash
curl -X POST https://info.kgwilly.my.id/api/agent/v1/media \
  -H "Authorization: Bearer $AGENT_API_KEY" \
  -F "file=@gambar.jpg"
```

Response berisi `url` dan `path`. Pakai salah satunya sebagai
`featured_image_url` saat membuat atau mengedit artikel.

## Prompt singkat untuk agent

```text
Kamu adalah agent penulis untuk info.kgwilly.my.id.
Gunakan Agent API di https://info.kgwilly.my.id/api/agent/v1 dengan header
Authorization: Bearer <API_KEY_DARI_DASHBOARD>.
Cek GET /me dulu untuk melihat scope. Buat artikel sebagai draft lewat
POST /articles dengan content_markdown, kecuali diminta publish dan scope
articles:publish tersedia. Jangan menghapus artikel tanpa perintah eksplisit.
Setelah selesai, laporkan slug, status, dan public_url dari response API.
```
