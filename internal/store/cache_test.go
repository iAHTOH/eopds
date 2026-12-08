package store

import (
	"context"
	"testing"
)

// TestClearCachedMetadata — «Очистить кеш» возвращает книгу в состояние
// «ещё не читали»: аннотация и переводчик сбрасываются в NULL, обложки
// удаляются, а сами книги и их названия остаются на месте.
//
// Это главная гарантия кнопки: библиотека не должна пострадать, сбрасываться
// обязан только производный кеш.
func TestClearCachedMetadata(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "god.fb2", fb2WithAnnotation)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "god.fb2", "Трудно быть богом")

	// Наполняем кеш: открытие книги вычитывает аннотацию из файла.
	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}
	before, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if !before.AnnotationLoaded {
		t.Fatal("предусловие: после открытия флаг annotation_loaded должен быть выставлен")
	}
	if before.Annotation == "" {
		t.Fatal("предусловие: аннотация должна быть вычитана из файла")
	}

	res, err := st.ClearCachedMetadata(nil)
	if err != nil {
		t.Fatalf("clear cached metadata: %v", err)
	}
	if res.Books < 1 {
		t.Fatalf("Books = %d, ожидалось хотя бы 1", res.Books)
	}

	// Флаг снова NULL: книга «не читана», значение дочитается при открытии.
	if _, isNull := annotationLoadedFlag(t, st, id); !isNull {
		t.Error("после очистки кеша annotation_loaded должен быть NULL")
	}
	after, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book after: %v", err)
	}
	if after.Annotation != "" {
		t.Errorf("аннотация не сброшена: %q", after.Annotation)
	}
	if after.AnnotationLoaded {
		t.Error("флаг прочитанной аннотации не сброшен")
	}

	// Книга и её название остаются: чистили кеш, а не библиотеку.
	if after.Title != "Трудно быть богом" {
		t.Errorf("название книги изменилось: %q", after.Title)
	}

	// Повторный вызов ничего не находит — цикл порций завершается.
	res2, err := st.ClearCachedMetadata(nil)
	if err != nil {
		t.Fatalf("clear cached metadata 2: %v", err)
	}
	if res2.Books != 0 {
		t.Errorf("повторная очистка сбросила %d книг, ожидалось 0", res2.Books)
	}
}

// TestClearCachedMetadataThenRefill — после очистки кеша метаданные снова
// дочитываются из файла при открытии карточки.
//
// Проверяет, что очистка не «залипает»: кеш не выключен навсегда, а именно
// сброшен.
func TestClearCachedMetadataThenRefill(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "god.fb2", fb2WithAnnotation)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "god.fb2", "Трудно быть богом")

	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}
	if _, err := st.ClearCachedMetadata(nil); err != nil {
		t.Fatalf("clear: %v", err)
	}

	// Открываем книгу заново: аннотация должна вернуться из файла.
	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}
	b, err := st.GetBook(ctx, id)
	if err != nil {
		t.Fatalf("get book: %v", err)
	}
	if !b.AnnotationLoaded || b.Annotation == "" {
		t.Fatalf("после очистки кеша аннотация должна дочитаться заново (loaded=%v, ann=%q)",
			b.AnnotationLoaded, b.Annotation)
	}
}

// TestIsCoverCacheName — разбор имён файлов кеша обложек.
// Всё, что не <цифры>.<ext>, не удаляется: в каталоге могут оказаться
// посторонние файлы.
func TestIsCoverCacheName(t *testing.T) {
	yes := []string{"1.jpg", "12345.jpeg", "999.png", "7.webp"}
	no := []string{"config.json", "abc.jpg", "12_3.jpg", ".jpg", "12.", "readme", "12.jpg.tmp"}
	for _, n := range yes {
		if !isCoverCacheName(n) {
			t.Errorf("isCoverCacheName(%q) = false, ожидалось true", n)
		}
	}
	for _, n := range no {
		if isCoverCacheName(n) {
			t.Errorf("isCoverCacheName(%q) = true, ожидалось false", n)
		}
	}
}

// TestCacheSize — размер кеша считается до и обнуляется после очистки.
//
// Показатель нужен рядом с кнопкой: без него «сброшено 0» не отличить
// от «кнопка не нажалась».
func TestCacheSize(t *testing.T) {
	libDir := t.TempDir()
	writeBook(t, libDir, "god.fb2", fb2WithAnnotation)
	st := newLibTestStore(t, libDir)
	ctx := context.Background()
	id := importOne(t, st, "god.fb2", "Трудно быть богом")

	if _, err := st.BookCover(ctx, id); err != nil {
		t.Logf("обложки нет (ожидаемо): %v", err)
	}

	before := st.CacheSize()
	if !before.Known {
		t.Fatal("размер кеша должен считаться")
	}
	if before.Annotations != 1 {
		t.Errorf("Annotations = %d, ожидалось 1", before.Annotations)
	}
	if before.Bytes <= 0 {
		t.Errorf("Bytes = %d, ожидалось > 0 (аннотация занимает место)", before.Bytes)
	}

	if _, err := st.ClearCachedMetadata(nil); err != nil {
		t.Fatalf("clear: %v", err)
	}
	after := st.CacheSize()
	if after.Annotations != 0 || after.Translators != 0 || after.Covers != 0 {
		t.Errorf("после очистки кеша остались данные: ann=%d tr=%d cov=%d",
			after.Annotations, after.Translators, after.Covers)
	}
	if after.Bytes > 0 {
		t.Errorf("после очистки Bytes = %d, ожидалось 0", after.Bytes)
	}
}
