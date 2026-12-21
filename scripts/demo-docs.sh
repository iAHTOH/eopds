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
#   EOPDS_DEMO_BOOKS=/path/to/books EOPDS_DEMO_SEED=/path/to/seed \
#     sh scripts/demo-docs.sh
#
# Переменные:
#   EOPDS_DEMO_BOOKS      каталог демо-книг (обязательно)
#   EOPDS_DEMO_SEED       каталог эталона SQLite; если задан, эталон
#                         пересобирается, иначе обновится только книга
#   EOPDS_DEMO_CONTAINER  контейнер демо для перезапуска (по умолчанию eopds-demo)
#   EOPDS_DEMO_IMAGE      образ EOPDS (по умолчанию ghcr.io/iahtoh/eopds:latest)
#   EOPDS_DEMO_FOLDER     папка книги в демо-каталоге (по умолчанию «Документация»)
set -eu

repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
books=${EOPDS_DEMO_BOOKS:?укажите EOPDS_DEMO_BOOKS: каталог демо-книг}
image=${EOPDS_DEMO_IMAGE:-ghcr.io/iahtoh/eopds:latest}
folder=${EOPDS_DEMO_FOLDER:-Документация}
container=${EOPDS_DEMO_CONTAINER:-eopds-demo}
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

if [ -n "${EOPDS_DEMO_SEED:-}" ]; then
	if [ ! -d "$EOPDS_DEMO_SEED" ]; then
		echo "нет каталога эталона: $EOPDS_DEMO_SEED" >&2
		exit 1
	fi
	# Эталон собирается заново: demo-seed не пересобирает существующий.
	docker run --rm --user 1000:1000 \
		-e DEMO_MODE=true \
		-e EOPDS_ROOT_LIB=/books \
		-e EOPDS_DEMO_DIR=/seed \
		-v "$books:/books:ro" \
		-v "$EOPDS_DEMO_SEED:/seed" \
		"$image" demo-seed
	# Демо читает эталон при старте: без перезапуска книга не появится.
	if docker inspect "$container" >/dev/null 2>&1; then
		docker restart "$container" >/dev/null
	fi
fi

echo "готово: $books/$book"
