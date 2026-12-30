# EOPDS — Easy OPDS

[Live demo](https://demo.eopds.ru/) · [Support forum](https://eopds.ru/) · [Русский](README_RUS.md) · [Documentation in Russian](docs/README.md) · [Latest release](https://github.com/iAHTOH/eopds/releases/latest)

**A personal ebook library on your own server.** Bring FB2, EPUB, PDF, DjVu, Office documents and other ebook formats,
including ZIP archives, into one catalogue. Read in your browser, connect an OPDS app,
or get books in Telegram and WhatsApp.

On the [demo sign-in page](https://demo.eopds.ru/login), choose Reader,
Moderator, or Administrator. Demo data resets every 30 minutes.

## Catalogue and reader

These screenshots show EOPDS with a demo collection. Select an image to
open it at full size.

| Mobile catalogue | Book details | Open book in the mobile reader |
| --- | --- | --- |
| [<img src="docs/img/catalog-mobile.webp" width="240" alt="EOPDS mobile catalogue with search and book covers">](docs/img/catalog-mobile.webp) | [<img src="docs/img/book-mobile.webp" width="240" alt="Book details with a cover, description, and read button">](docs/img/book-mobile.webp) | [<img src="docs/img/reader-mobile.webp" width="240" alt="Open book text and page counter in the EOPDS mobile reader">](docs/img/reader-mobile.webp) |

### On a computer

| Library home | Open book in the desktop reader |
| --- | --- |
| [<img src="docs/img/library-desktop.webp" width="360" alt="EOPDS home page with new arrivals and a personal bookshelf">](docs/img/library-desktop.webp) | [<img src="docs/img/reader-desktop.webp" width="360" alt="Open book in the desktop reader with dark theme and page navigation">](docs/img/reader-desktop.webp) |

[Online reader guide](docs/guide/reader.md)

## Features

- **Read on a phone or computer.** The online reader supports FB2, PDF, DjVu and EPUB, with saved reading positions, page navigation, illustrations and adjustable text size or zoom.
- **Personalize the interface.** Switch between light and dark themes with one button. Switch between English and Russian from the header or mobile menu.
- **Browse large collections.** Search by title, author, or series, browse FictionBook genres and new arrivals, and keep a personal bookshelf. A book can belong to several genres. Book pages show covers, descriptions, ratings, and reviews.
- **Use OPDS and download books.** Connect a reading app over OPDS 1.2 or 2.0. Download original files or convert FB2 to EPUB 2, EPUB 3, or Kobo EPUB.
- **Get books and notifications in chat.** Registered readers can search and receive files in a private bot chat. Readers can opt in to new-arrival digests and private message notifications in their profiles.
- **Host it yourself.** Run a single Go executable or a Docker image on Linux amd64 or arm64, with SQLite or PostgreSQL.

## Quick start

1. Choose [SQLite in one container or EOPDS with PostgreSQL](docs/admin/install.md).
   Both options include a ready `compose.yaml`. If you already cloned this
   repository, use the [guide for the bundled stack](docs/deploy/docker.md#postgresql-с-compose).
2. Open <http://127.0.0.1:8080/install> on the server (for a remote server,
   follow the SSH tunnel steps in the installation guide). For SQLite use
   `/config/eopds.db`; for PostgreSQL from the example use host `db`, port
   `5432`, and the credentials from `.env`.
3. Create the administrator, sign in, and run a scan of `/books` in
   **Settings → Scanning**.

File scans skip unchanged books and ZIP archives. EOPDS reads metadata
from INPX indexes alongside other book formats, preserves the folder tree,
and loads covers and missing descriptions on demand. [Scanner guide](docs/admin/scanner.md)

In **Settings → General**, set the base URL readers use to reach your
library. **Profile → OPDS** shows the catalogue URL, setup instructions,
and available download preferences. With SMTP configured, readers also
receive the instructions after confirming their email address.
[OPDS guide](docs/guide/opds.md)

[Docker and SQLite setup](docs/deploy/docker.md) · [Updating from the web interface](docs/admin/self-update.md)

## Telegram and WhatsApp

An administrator connects the bot in the web interface. Readers link
their chat accounts from their EOPDS profiles. In a private chat, they can
search by title, author, or series and receive original files allowed by
their account permissions. Books received in chat appear on their
personal bookshelf.

| Messenger | Setup |
| --- | --- |
| **Telegram** | Create a bot in BotFather and enter the token under **Settings → Telegram**. Readers go to **Profile → Telegram** and start the bot from the linking URL. [Telegram setup guide](docs/guide/telegram.md) |
| **WhatsApp** | Open **Settings → WhatsApp** and scan the QR code as a linked device. Readers go to **Profile → WhatsApp** and send a one-time code to the chat. [WhatsApp setup guide](docs/guide/whatsapp.md) |

[Deploy a public demo (Russian)](docs/deploy/demo.md)

## Support and community

Ask questions, share experience and discuss EOPDS on the [support forum](https://eopds.ru/).
Bug reports and feature requests are welcome in [GitHub Issues](https://github.com/iAHTOH/eopds/issues);
please report security issues privately as described in [SECURITY.md](SECURITY.md).

## License

GNU General Public License v3.0 or later. [License](LICENSE) · [NOTICE](NOTICE)
