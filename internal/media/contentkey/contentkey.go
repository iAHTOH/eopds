// Package contentkey считает ключ содержимого книги.
//
// Ключ не зависит от пути, имени файла и метаданных: он остаётся тем же
// после переименования и переезда файла, поэтому к нему можно привязывать
// пользовательские данные (полка, закладки, оценки, отзывы) и переносить
// их в резервной копии.
//
// Для файла на диске читаются размер и края файла (первые и последние
// 128 КБ; файлы до 512 КБ — целиком). Для книги внутри ZIP достаточно
// заголовка записи: размер, CRC32 и способ сжатия уже лежат в архиве,
// распаковывать её не нужно.
//
// Версия алгоритма входит в ключ: "k1:...". Если понадобится другой способ,
// старые ключи останутся узнаваемыми.
package contentkey

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
)

// Version — префикс ключа, чтобы отличать версии алгоритма.
const Version = "k1:"

// Chunk — сколько байт читается с начала и с конца файла.
const Chunk = 128 << 10

// SmallLimit — файлы до этого размера хешируются целиком.
const SmallLimit = 4 * Chunk

// KeyFile считает ключ файла на диске.
func KeyFile(r io.ReaderAt, size int64) (string, error) {
	if size < 0 {
		return "", fmt.Errorf("contentkey: отрицательный размер файла %d", size)
	}
	h := sha256.New()
	var sz [8]byte
	binary.BigEndian.PutUint64(sz[:], uint64(size))
	h.Write(sz[:])
	if size <= SmallLimit {
		if _, err := io.Copy(h, io.NewSectionReader(r, 0, size)); err != nil {
			return "", err
		}
		return Version + hex.EncodeToString(h.Sum(nil)), nil
	}
	if _, err := io.Copy(h, io.NewSectionReader(r, 0, Chunk)); err != nil {
		return "", err
	}
	if _, err := io.Copy(h, io.NewSectionReader(r, size-Chunk, Chunk)); err != nil {
		return "", err
	}
	return Version + hex.EncodeToString(h.Sum(nil)), nil
}

// KeyZipEntry считает ключ записи ZIP по заголовку, без распаковки.
// Имя записи в ключ не входит: при пересборке архива оно может меняться,
// а содержимое остаётся тем же.
func KeyZipEntry(f *zip.File) string {
	return KeyZipHeader(f.UncompressedSize64, f.CRC32, f.Method)
}

// KeyZipHeader считает ключ записи ZIP по её полям (для случаев, когда
// файл архива уже закрыт и остались только сохранённые значения).
func KeyZipHeader(size uint64, crc uint32, method uint16) string {
	h := sha256.New()
	h.Write([]byte("zip\x00"))
	var b [13]byte
	binary.BigEndian.PutUint64(b[:8], size)
	binary.BigEndian.PutUint32(b[8:12], crc)
	b[12] = byte(method)
	h.Write(b[:])
	return Version + hex.EncodeToString(h.Sum(nil))
}
