# eopds — Easy OPDS

**Self-hosted OPDS book library, single Go binary.**
_Русская версия: [README_RUS.md](README_RUS.md)._

![eopds main page](docs/img/main-page.jpg)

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
  Can also read an **INPX** index — see [the section below](#inpx-index-faster-but-different).
- **Catalog**: catalogs/folders, authors, series, genres, search, new arrivals.
- **Reader**: built-in FB2 reader with saved position; on-the-fly **FB2 → EPUB**
  (EPUB 2/3, kepub) for downloads.
- **Translator**: shown on the book page when the FB2 file carries one.
- **Restricted access**: books removed from the public catalogue stay visible,
  but only users granted the right can download them.
- **Community**: bookshelf, ratings & reviews, popular books, direct messages,
  system event log.
- **Notifications**: SMTP setup & MX checks, unread-DM e-mail, new-arrivals digest.
- **Admin**: dashboard & stats, scan control, user management, roles
  (`admin` / `moderator` / `reader`), library cleanup.
- **Self-update**: release check, binary replacement and Docker OTA.

## INPX index: faster, but different

If your folders already contain an `.inpx` index (public collections such as
Flibusta are shipped that way), the scanner can take metadata straight from it.
That is orders of magnitude faster than unpacking every ZIP.

But the difference is not only speed. **The set of books and how they look also
differ**, and this is a deliberate trade-off rather than an omission:

- **Number of books.** The index has rows flagged `DEL=1` — books removed from
  the library catalogue (about 16%, roughly 114k out of 713k rows). When walking
  files, such books are found and imported like any other: the files themselves
  carry no deletion flag. With the index they are skipped by default. The
  **"Import removed books"** switch brings them back with a *Restricted* badge;
  exact duplicates of books already present are still not imported twice.
- **How books look.** The index has neither annotations nor covers. A repeat
  INPX scan keeps annotations already in the database. The book page loads a
  missing annotation from the FB2 file, and the cover is extracted on the
  first image request. Search suggestions show annotations already in the database.

In short: enable INPX for large collections where walking files takes hours.
For a small library, regular file walking gives more complete book cards.

## Restricted access

Books marked *Restricted* are those removed from the public catalogue (in the
index that is `DEL=1` without a live copy). Such a book is visible to everyone:
title, authors, series, cover. But downloading and in-browser reading are
allowed only to users granted the right in their profile (administrators and
moderators always have it). Disabling import skips new removed books. Books
already in the catalogue remain there with restricted access.

## Quick start (Docker Compose)

> Only Docker with the Compose plugin is required. The ready image is pulled
> from GHCR — no build from sources needed.

```bash
git clone https://github.com/iAHTOH/eopds.git
cd eopds

# 1) Set the DB password (there is no default — compose won't start without it).
cp .env.example .env
sed -i "s/CHANGE_ME_USE_STRONG_PASSWORD/$(openssl rand -base64 24)/" .env
# optionally set the books directory: EOPDS_BOOKS_DIR in .env

# 2) Bring up the stack (server + PostgreSQL).
docker compose up -d
```

Open `http://localhost:8080/install` and follow the wizard: it creates the DB
schema and the root admin. In the DB step use the same `host/port/name/user/
password` as in `.env` (for the `db` service: `db:5432`, name — `EOPDS_DB_NAME`).

To build from sources instead of the ready image use `docker compose up -d --build`.

## Configuration

Environment variables: `EOPDS_SERVER_ADDR` (default `:8080`), `EOPDS_DB_*`,
`EOPDS_CONFIG_DIR` (`/config`), `EOPDS_ROOT_LIB` (`/books`). See
[docs/](docs/) for the full reference.

## License

GNU General Public License v3.0 or later — see [LICENSE](LICENSE).
**Inspired by the ideas of OPDS catalogs** — see [NOTICE](NOTICE).
