package store

// Сброс кеша метаданных книг (Настройки → Сканирование → «Очистить кеш»).
//
// Что считается «кешем»: данные, которые дочитываются из файла книги уже
// после скана, при первом открытии карточки:
//
//   - обложки: записи book_covers + файлы в <config>/covers/<id>.<ext>;
//   - аннотация и флаг annotation_loaded (NULL = «ещё не читали»);
//   - переводчик (NULL = «ещё не читали»).
//
// Зачем сбрасывать: файлы на диске заменили (исправили кодировку, дописали
// аннотацию), а в БД остался старый или пустой результат. Полный перескан
// для этого не нужен: 700k+ книг — это часы.
//
// Сбрасываются ТОЛЬКО закешированные поля. Названия, авторы, жанры, серии
// и сами книги остаются на месте: библиотека после очистки кеша полностью
// работоспособна, метаданные просто дочитаются заново.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ClearCacheResult — что сброшено.
type ClearCacheResult struct {
	Books       int64 // книг, у которых сброшены аннотация/переводчик
	Annotations int64 // из них были с аннотацией в кеше
	Translators int64 // из них были с переводчиком в кеше
	Covers      int64 // записей обложек удалено
	CoverFiles  int64 // файлов кеша обложек удалено
	Batches     int   // сколько порций обработано
}

// CacheProgress — состояние сброса кеша (для плашки прогресса).
type CacheProgress struct {
	Batches int   `json:"batches"`
	Books   int64 `json:"books"`
	Covers  int64 `json:"covers"`
}

// clearCacheBatchSize — размер порции при массовом сбросе.
//
// Один UPDATE на 700k строк держит блокировку на всю операцию и раздувает
// WAL разом (в несколько раз больше таблицы). Порции по 10k дают короткие
// транзакции: сайт остаётся доступным, а в журнал не прилетает
// предупреждение о долгой транзакции.
const clearCacheBatchSize = 10000

// ClearCachedMetadata сбрасывает кеш обложек, аннотаций и переводчиков.
//
// Работает порциями, чтобы не блокировать таблицу надолго. onProgress
// вызывается после каждой порции (может быть nil).
func (s *DBStore) ClearCachedMetadata(onProgress func(CacheProgress)) (ClearCacheResult, error) {
	var res ClearCacheResult

	// 1) Обложки: сначала записи БД, затем файлы кеша.
	//    Вид обложек не различаем: это целиком производные данные, они
	//    извлекутся заново при открытии карточки.
	n, err := s.db.Exec("DELETE FROM book_covers")
	if err != nil {
		return res, fmt.Errorf("store: clear cache: covers: %w", err)
	}
	res.Covers, _ = n.RowsAffected()
	res.CoverFiles = s.removeCoverCacheFiles()

	// 2) Аннотации и переводчики — порциями по id.
	for {
		batch, more, err := s.clearCacheBatch()
		if err != nil {
			return res, err
		}
		res.Books += batch.Books
		res.Annotations += batch.Annotations
		res.Translators += batch.Translators
		res.Batches++
		if onProgress != nil {
			onProgress(CacheProgress{
				Batches: res.Batches,
				Books:   res.Books,
				Covers:  res.Covers,
			})
		}
		if !more {
			break
		}
	}
	return res, nil
}

// removeCoverCacheFiles удаляет файлы <cacheDir>/<id>.<ext>.
//
// Ошибки удаления отдельных файлов не фатальны: записи в БД уже удалены,
// поэтому обложки не будут найдены по индексу и извлекутся заново.
// Считаем удалённое, чтобы показать в UI.
func (s *DBStore) removeCoverCacheFiles() int64 {
	if s.cacheDir == "" {
		return 0
	}
	entries, err := os.ReadDir(s.cacheDir)
	if err != nil {
		return 0 // каталога нет — кеш пуст
	}
	var removed int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// В кеше только файлы вида "<id>.<ext>"; прочее не трогаем, чтобы
		// не удалить случайно положенное посторонним.
		if !isCoverCacheName(name) {
			continue
		}
		if err := os.Remove(filepath.Join(s.cacheDir, name)); err == nil {
			removed++
		}
	}
	return removed
}

// isCoverCacheName проверяет имя файла кеша обложек: <цифры>.<расширение>.
func isCoverCacheName(name string) bool {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return false
	}
	for i := 0; i < dot; i++ {
		if name[i] < '0' || name[i] > '9' {
			return false
		}
	}
	return true
}

// clearCacheBatch сбрасывает одну порцию. more=false — больше сбрасывать нечего.
func (s *DBStore) clearCacheBatch() (ClearCacheResult, bool, error) {
	var r ClearCacheResult

	ids, annIDs, trIDs, err := s.selectCacheIDs()
	if err != nil {
		return r, false, err
	}
	if len(ids) == 0 {
		return r, false, nil
	}

	// Placeholders по диалекту: $1,$2,... для PG, ? для SQLite.
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = s.ph(i + 1)
		args[i] = id
	}
	// annotation — NOT NULL DEFAULT '' (см. миграцию 0001), поэтому сброс
	// ставит пустую строку, а «не читали» определяется флагом
	// annotation_loaded = NULL. translator сбрасывается именно в NULL.
	q := "UPDATE books SET annotation = '', annotation_loaded = NULL, translator = NULL WHERE id IN (" +
		strings.Join(ph, ",") + ")"
	if _, err := s.db.Exec(q, args...); err != nil {
		return r, false, fmt.Errorf("store: clear cache: update: %w", err)
	}

	r.Books = int64(len(ids))
	r.Annotations = int64(len(annIDs))
	r.Translators = int64(len(trIDs))
	return r, len(ids) >= clearCacheBatchSize, nil
}

// selectCacheIDs возвращает порцию книг, у которых есть что сбрасывать,
// и отдельно — сколько среди них с аннотацией и с переводчиком.
func (s *DBStore) selectCacheIDs() (ids, annIDs, trIDs []int64, err error) {
	// Условие повторяет смысл «есть кеш»: аннотация непустая ИЛИ флаг
	// выставлен, ИЛИ переводчик не NULL. Пустая аннотация без флага — это
	// исходное состояние, такие строки не трогаем (иначе цикл не кончится).
	q := "SELECT id, CASE WHEN annotation <> '' OR annotation_loaded IS NOT NULL THEN 1 ELSE 0 END, " +
		"CASE WHEN translator IS NOT NULL THEN 1 ELSE 0 END FROM books " +
		"WHERE annotation <> '' OR annotation_loaded IS NOT NULL OR translator IS NOT NULL " +
		"ORDER BY id LIMIT " + fmt.Sprint(clearCacheBatchSize)
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("store: clear cache: select: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var hasAnn, hasTr int
		if err := rows.Scan(&id, &hasAnn, &hasTr); err != nil {
			return nil, nil, nil, err
		}
		ids = append(ids, id)
		if hasAnn == 1 {
			annIDs = append(annIDs, id)
		}
		if hasTr == 1 {
			trIDs = append(trIDs, id)
		}
	}
	return ids, annIDs, trIDs, rows.Err()
}

// CacheSize — размер кеша метаданных (для показа рядом с кнопкой очистки).
type CacheSize struct {
	Known       bool  `json:"known"`       // удалось ли что-то посчитать
	Bytes       int64 `json:"bytes"`       // суммарный размер покрытия и аннотаций
	Files       int64 `json:"files"`       // число файлов в файловом кеше обложек
	Covers      int64 `json:"covers"`      // записей в book_covers
	CoverBytes  int64 `json:"cover_bytes"` // размер файлов кеша обложек
	Annotations int64 `json:"annotations"` // книг с непустой аннотацией
	Translators int64 `json:"translators"` // книг с заполненным переводчиком
}

// CacheSize считает текущий размер кеша метаданных.
//
// Считаем то, что реально занимает место: файлы обложек на диске
// (<config>/covers) и текст аннотаций в БД. Число файлов и записей нужно
// для наглядности: «сброшено 0» иначе выглядит как поломка.
//
// Ошибки подсчёта не считаем фатальными: страница настроек не должна
// падать из-за того, что каталог не читается. Тогда Known = false и UI
// пишет «размер неизвестен».
func (s *DBStore) CacheSize() CacheSize {
	var cs CacheSize

	// Файлы кеша обложек.
	if s.cacheDir != "" {
		if entries, err := os.ReadDir(s.cacheDir); err == nil {
			cs.Known = true
			for _, e := range entries {
				if e.IsDir() || !isCoverCacheName(e.Name()) {
					continue
				}
				info, ierr := e.Info()
				if ierr != nil {
					continue
				}
				cs.Files++
				cs.CoverBytes += info.Size()
			}
		}
	}

	// Записи и текст в БД. octet_length разный в SQLite (length) и PG
	// (octet_length для text = байты), поэтому считаем через два запроса
	// с общим условием, а размер аннотаций берём в символах — этого
	// достаточно для оценки «сколько занимает кеш».
	q := "SELECT count(*), coalesce(sum(length(annotation)), 0) FROM books WHERE annotation <> ''"
	var cnt, annBytes int64
	if err := s.db.QueryRow(q).Scan(&cnt, &annBytes); err == nil {
		cs.Known = true
		cs.Annotations = cnt
		cs.Bytes += annBytes
	}

	// Переводчик: сам текст невелик, считаем только число книг.
	if err := s.db.QueryRow("SELECT count(*) FROM books WHERE translator IS NOT NULL").Scan(&cs.Translators); err == nil {
		cs.Known = true
	}

	// Обложки: записи в таблице (файлы уже посчитаны выше).
	if err := s.db.QueryRow("SELECT count(*) FROM book_covers").Scan(&cs.Covers); err == nil {
		cs.Known = true
	}

	cs.Bytes += cs.CoverBytes
	return cs
}
