# Подключение читалки по OPDS

Добавьте каталог с адресом `https://library.example.com/opds` и впишите
логин и пароль EOPDS в настройках читалки. Поддерживается HTTP Basic.
Без входа сервер возвращает HTTP 401.

Если клиент не указывает формат, EOPDS отдаёт OPDS 1.2 (Atom).
Для OPDS 2.0 используйте `/opds?format=json` или отправьте
`Accept: application/opds+json`. Если в заголовке запрошен и Atom, Atom
имеет приоритет. Значения `format=atom` и `format=json` позволяют выбрать
формат явно.

| Путь | Содержимое |
| --- | --- |
| `/opds` | Главная страница каталога |
| `/opds/new`, `/opds/books` | Новинки и книги. В `/opds/books` действуют фильтры `author`, `series`, `genre` |
| `/opds/authors`, `/opds/series` | Указатели |
| `/opds/genres`, `/opds/genres?group=sf` | Разделы справочника и жанры выбранного раздела |
| `/opds/search?q=…` | Поиск по названию. Также принимается `searchTerms` |
| `/opds/search.xml` | Описание поиска OpenSearch |

Ленты с несколькими страницами содержат ссылки навигации. Ссылки на файлы
ведут к тем же обработчикам скачивания, что и веб-каталог. Права на
ограниченные книги проверяются при выдаче файла.

```bash
curl -u reader https://library.example.com/opds
curl -u reader 'https://library.example.com/opds?format=json'
```
