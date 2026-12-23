package contentkey

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "book.fb2")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func keyOfFile(t *testing.T, p string) string {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	k, err := KeyFile(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Ключ не зависит от имени и расположения файла.
func TestKeyFileStableAcrossRename(t *testing.T) {
	data := bytes.Repeat([]byte("книга "), 50000)
	p1 := writeFile(t, data)
	k1 := keyOfFile(t, p1)

	p2 := filepath.Join(t.TempDir(), "другое-имя.fb2")
	if err := os.WriteFile(p2, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if k2 := keyOfFile(t, p2); k2 != k1 {
		t.Errorf("после переименования ключ изменился: %s != %s", k1, k2)
	}
}

// Разные книги с одинаковым размером различаются.
func TestKeyFileDiffers(t *testing.T) {
	a := append(bytes.Repeat([]byte("a"), 600), 'X')
	b := append(bytes.Repeat([]byte("a"), 600), 'Y')
	if keyOfFile(t, writeFile(t, a)) == keyOfFile(t, writeFile(t, b)) {
		t.Error("разные файлы одинакового размера дали одинаковый ключ")
	}
	// Разный размер при одинаковом начале и конце.
	c := append(bytes.Repeat([]byte("a"), 700), 'X')
	if keyOfFile(t, writeFile(t, a)) == keyOfFile(t, writeFile(t, c)) {
		t.Error("файлы разного размера дали одинаковый ключ")
	}
}

// Большой файл: меняется только середина — ключ тот же, меняется начало
// или конец — ключ другой.
func TestKeyFileLarge(t *testing.T) {
	base := bytes.Repeat([]byte("m"), SmallLimit+10*Chunk)
	p1 := writeFile(t, base)
	k1 := keyOfFile(t, p1)

	mid := append([]byte(nil), base...)
	mid[SmallLimit/2] = 'Z'
	if got := keyOfFile(t, writeFile(t, mid)); got != k1 {
		t.Error("изменение середины файла изменило ключ")
	}

	end := append([]byte(nil), base...)
	end[len(end)-10] = 'Z'
	if got := keyOfFile(t, writeFile(t, end)); got == k1 {
		t.Error("изменение конца файла не изменило ключ")
	}
}

// Ключ записи ZIP зависит от содержимого, а не от имени записи.
func TestKeyZipEntry(t *testing.T) {
	mk := func(name string, data []byte) string {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		return KeyZipEntry(zr.File[0])
	}

	data := []byte("<FictionBook>книга</FictionBook>")
	a := mk("a/book.fb2", data)
	b := mk("b/other-name.fb2", data)
	if a != b {
		t.Errorf("ключ записи зависит от имени: %s != %s", a, b)
	}
	if c := mk("a/book.fb2", append(data, '!')); c == a {
		t.Error("разное содержимое записей дало одинаковый ключ")
	}
	if !strings.HasPrefix(a, Version) {
		t.Errorf("ключ без версии: %q", a)
	}
}
