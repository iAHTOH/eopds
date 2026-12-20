# eopds — Easy OPDS

[Русский](README_RUS.md) · [Documentation in Russian](docs/README.md)

A self-hosted ebook library in a single Go executable. EOPDS scans FB2 files
and ZIP archives, serves OPDS 1.2 and 2.0, and lets you read books in a browser.
Downloads can convert FB2 to EPUB 2, EPUB 3, or Kobo EPUB. The web interface
includes search, a bookshelf, ratings, and reviews. Registered users can
also search for books and receive files in a private Telegram chat.

![EOPDS main page](docs/img/main-page.jpg)

## Quick start

```bash
git clone https://github.com/iAHTOH/eopds.git
cd eopds
cp .env.example .env
```

Set a PostgreSQL password in `.env` and use `EOPDS_BOOKS_DIR` to point to
your books on the host. Run `docker compose up -d` and open
`http://localhost:8080/install`. In the PostgreSQL setup, use host `db`,
port `5432`, and the database name and credentials from `.env`. Sign in as
the administrator and scan `/books` from Settings.

See the [Docker guide](docs/deploy/docker.md) for SQLite, networking, and
building from source. Add the `/opds` URL and your EOPDS credentials to
your reading app. [OPDS guide](docs/go/opds.md)

To enable the optional bot, set `EOPDS_TELEGRAM_BOT_TOKEN` for the server.
Users link their account under **Profile → Telegram**.
[Telegram setup guide (Russian)](docs/go/telegram.md)

## Scanning

File scans skip unchanged FB2 files and ZIP archives. With INPX enabled,
EOPDS uses indexed metadata when an index is present. The book page loads
a missing annotation from FB2, and the cover is extracted on request.

INPX entries marked `DEL=1` represent books removed from the public
catalogue. Their import is configurable. Reading or downloading a book
marked Restricted requires the corresponding permission.
[Scanner guide](docs/go/scanner.md)

## License

GNU General Public License v3.0 or later. [License](LICENSE) · [NOTICE](NOTICE)
