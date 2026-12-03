# eopds — Easy OPDS

**Self-hosted OPDS book library, single Go binary.**
_Русская версия: [README_RUS.md](README_RUS.md)._

eopds serves your personal e-book collection: it scans the library, provides a
web UI for browsing and reading, an admin panel, and an OPDS catalog for
e-readers (Moon+, FBReader, KOReader, PocketBook, Aldiko …).

## Highlights

- **Single binary** — one Go executable, no CGO, stdlib-first.
- **Browser setup** — `/install` wizard creates the schema and the root admin.
- **PostgreSQL or SQLite** — choose at install.
- **Two OPDS profiles** — OPDS 1.2 (Atom) and OPDS 2.0 (JSON) from one dataset.
- **Light/dark themes**, ru/en localization, responsive layout.

## Features

- **Scanner**: parallel traversal, FB2 + ZIP archives, incremental scans.
- **Catalog**: catalogs/folders, authors, series, genres, search, new arrivals.
- **Reader**: built-in FB2 reader with saved position; on-the-fly **FB2 → EPUB**
  (EPUB 2/3, kepub) for downloads.
- **Community**: bookshelf, ratings & reviews, popular books, direct messages,
  system event log.
- **Notifications**: SMTP setup & MX checks, unread-DM e-mail, new-arrivals digest.
- **Admin**: dashboard & stats, scan control, user management, roles
  (`admin` / `moderator` / `reader`), library cleanup.
- **Self-update**: release check, binary replacement and Docker OTA.

## Quick start

> Requires Go and Docker. The first build compiles everything from sources.

```bash
git clone https://github.com/iAHTOH/eopds.git
cd eopds
docker build -t eopds .
docker run -d --name eopds -p 8080:8080 -v eopds-data:/config -v /path/to/books:/books:ro eopds
```

Open `http://localhost:8080/install` and follow the wizard.

## Configuration

Environment variables: `EOPDS_SERVER_ADDR` (default `:8080`), `EOPDS_DB_*`,
`EOPDS_CONFIG_DIR` (`/config`), `EOPDS_ROOT_LIB` (`/books`). See
[docs/](docs/) for the full reference.

## License

GNU General Public License v3.0 or later — see [LICENSE](LICENSE).
**Inspired by the ideas of OPDS catalogs** — see [NOTICE](NOTICE).
