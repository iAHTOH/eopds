#!/bin/sh
# Обновление «Руководства EOPDS» в демостенде.
#
# Читалка EOPDS не открывает markdown, поэтому документация репозитория
# собирается в один EPUB и кладётся в каталог демо-книг. После этого
# пересобирается эталон демо: книга появляется в каталоге «Документация».
#
# Это обслуживание своего демостенда, а не пользовательская функция:
# скрипт запускает владелец демо на своём хосте после обновления образа.
#
# Использование:
#   EOPDS_DEMO_BOOKS=/path/to/books sh scripts/demo-docs.sh
#
# Переменные:
#   EOPDS_DEMO_BOOKS    каталог демо-книг (обязательно)
#   EOPDS_DEMO_COMPOSE  каталог compose-проекта демо; если задан, после
#                       сборки книги пересобирается эталон и перезапускается демо
#   EOPDS_DEMO_IMAGE    образ EOPDS (по умолчанию ghcr.io/iahtoh/eopds:latest)
#   EOPDS_DEMO_FOLDER   папка книги в демо-каталоге (по умолчанию «Документация»)
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
books=${EOPDS_DEMO_BOOKS:?укажите EOPDS_DEMO_BOOKS: каталог демо-книг}
image=${EOPDS_DEMO_IMAGE:-ghcr.io/iahtoh/eopds:latest}
folder=${EOPDS_DEMO_FOLDER:-Документация}
book="$folder/Руководство EOPDS.epub"

if [ ! -d "$books" ]; then
	echo "нет каталога демо-книг: $books" >&2
	exit 1
fi
mkdir -p "$books/$folder"

# Книгу собирает сам EOPDS: markdown превращается в EPUB с главами,
# оглавлением и встроенными картинками. Корень репозитория нужен ради
# README_RUS.md, SECURITY.md и иллюстраций docs/img.
docker run --rm --user 0:0 \
	-v "$repo:/repo:ro" \
	-v "$books:/books" \
	"$image" docs-epub --src /repo/docs --root /repo --out "/books/$book"

if [ -n "${EOPDS_DEMO_COMPOSE:-}" ]; then
	# Эталон собирается заново, иначе сканер не увидит новую книгу
	# (demo-seed --if-missing уже не пересобирает существующий эталон).
	cd "$EOPDS_DEMO_COMPOSE"
	docker compose run --rm --no-deps eopds-demo-seed demo-seed
	docker compose restart eopds-demo
fi

echo "готово: $books/$book"
