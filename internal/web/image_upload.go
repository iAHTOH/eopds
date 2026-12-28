package web

import (
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
)

const (
	uploadMaxSide   = 4096
	uploadMaxPixels = 16_000_000
)

var (
	errImageNone   = errors.New("no file")
	errImageFormat = errors.New("bad format")
	errImageSize   = errors.New("too large")
)

// readUploadedImage проверяет размер файла и габариты из заголовка до
// выделения памяти под пиксели. Для полного декодирования читаем файл заново.
func readUploadedImage(r *http.Request, field string, maxBytes int64) (image.Image, string, error) {
	file, header, err := r.FormFile(field)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", errImageNone, err)
	}
	defer file.Close()
	if header.Size > maxBytes {
		return nil, "", errImageSize
	}

	cfg, _, err := image.DecodeConfig(file)
	if err != nil {
		return nil, "", fmt.Errorf("%w: заголовок изображения: %w", errImageFormat, err)
	}
	if cfg.Width < 1 || cfg.Height < 1 {
		return nil, "", errImageFormat
	}
	if cfg.Width > uploadMaxSide || cfg.Height > uploadMaxSide || int64(cfg.Width)*int64(cfg.Height) > uploadMaxPixels {
		return nil, "", errImageSize
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, "", fmt.Errorf("возврат к началу изображения: %w", err)
	}
	img, format, err := image.Decode(file)
	if err != nil {
		return nil, "", fmt.Errorf("%w: декодирование изображения: %w", errImageFormat, err)
	}
	return img, format, nil
}
