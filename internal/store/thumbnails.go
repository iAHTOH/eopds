package store

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strconv"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	thumbnailWidth  = 200
	thumbnailHeight = 300
	thumbnailExt    = "thumbnail"
)

func (s *DBStore) BookThumbnail(ctx context.Context, id int64) (Cover, error) {
	if cover, ok := s.readThumbnail(id); ok {
		return cover, nil
	}
	value, err, _ := s.coverWork.Do("thumbnail:"+strconv.FormatInt(id, 10), func() (any, error) {
		if cover, ok := s.readThumbnail(id); ok {
			return cover, nil
		}
		cover, err := s.BookCover(ctx, id)
		if err != nil {
			return Cover{}, err
		}
		s.thumbnailMu.Lock()
		if ctx.Err() != nil {
			s.thumbnailMu.Unlock()
			return Cover{}, ctx.Err()
		}
		thumb, ok := makeThumbnail(cover)
		s.thumbnailMu.Unlock()
		if !ok || ctx.Err() != nil {
			return cover, nil
		}
		s.writeCoverFile(id, thumbnailExt, thumb.Data)
		return thumb, nil
	})
	if err != nil {
		return Cover{}, err
	}
	return value.(Cover), nil
}

func (s *DBStore) readThumbnail(id int64) (Cover, bool) {
	if s.cacheDir == "" {
		return Cover{}, false
	}
	data, err := os.ReadFile(filepath.Join(s.cacheDir, fmt.Sprintf("%d.%s", id, thumbnailExt)))
	return Cover{Data: data, ContentType: "image/webp"}, err == nil && len(data) > 0
}

func makeThumbnail(cover Cover) (Cover, bool) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(cover.Data))
	// Never allocate an unbounded decoded image from an imported book.
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return Cover{}, false
	}
	if cfg.Width <= thumbnailWidth && cfg.Height <= thumbnailHeight {
		return Cover{}, false
	}
	img, _, err := image.Decode(bytes.NewReader(cover.Data))
	if err != nil {
		return Cover{}, false
	}
	w, h := cfg.Width, cfg.Height
	if w > thumbnailWidth {
		w, h = thumbnailWidth, max(1, h*thumbnailWidth/w)
	}
	if h > thumbnailHeight {
		w, h = max(1, w*thumbnailHeight/h), thumbnailHeight
	}
	resized := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(resized, resized.Bounds(), img, img.Bounds(), draw.Src, nil)
	var output bytes.Buffer
	if err := nativewebp.Encode(&output, resized, &nativewebp.Options{CompressionLevel: nativewebp.BestSpeed}); err != nil {
		return Cover{}, false
	}
	return Cover{Data: output.Bytes(), ContentType: "image/webp"}, true
}
