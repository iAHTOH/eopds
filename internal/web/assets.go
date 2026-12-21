package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

type staticAsset struct {
	data, compressed []byte
	etag, gzipETag   string
}

type staticAssets struct {
	version string
	files   map[string]staticAsset
}

var assets = buildStaticAssets()

func buildStaticAssets() staticAssets {
	result := staticAssets{files: make(map[string]staticAsset)}
	digest := sha256.New()
	err := fs.WalkDir(staticFS, "static", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := staticFS.ReadFile(name)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		_, _ = digest.Write([]byte(name))
		_, _ = digest.Write(sum[:])
		a := staticAsset{data: data, etag: hex.EncodeToString(sum[:])}
		if path.Ext(name) == ".css" || path.Ext(name) == ".js" || path.Ext(name) == ".mjs" {
			var buf bytes.Buffer
			zip := gzip.NewWriter(&buf)
			_, _ = zip.Write(data)
			_ = zip.Close()
			if buf.Len() < len(data) {
				a.compressed = buf.Bytes()
				compressedSum := sha256.Sum256(a.compressed)
				a.gzipETag = hex.EncodeToString(compressedSum[:])
			}
		}
		result.files["/"+name] = a
		return nil
	})
	if err != nil {
		panic(err)
	}
	result.version = hex.EncodeToString(digest.Sum(nil))[:16]
	return result
}

func assetVersion() string { return assets.version }

func acceptsGzip(header string) bool {
	wildcard := false
	for _, value := range strings.Split(header, ",") {
		name, params, _ := strings.Cut(strings.TrimSpace(value), ";")
		allowed := true
		for _, param := range strings.Split(params, ";") {
			key, q, _ := strings.Cut(strings.TrimSpace(param), "=")
			if key == "q" {
				n, err := strconv.ParseFloat(q, 64)
				allowed = err == nil && n > 0 && n <= 1
			}
		}
		switch strings.ToLower(strings.TrimSpace(name)) {
		case "gzip":
			return allowed
		case "*":
			wildcard = allowed
		}
	}
	return wildcard
}

func serveStatic(w http.ResponseWriter, r *http.Request) {
	a, ok := assets.files[r.URL.Path]
	if !ok {
		http.FileServer(http.FS(staticFS)).ServeHTTP(w, r)
		return
	}
	if r.URL.Query().Get("v") == assets.version {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, no-cache")
	}
	data, etag := a.data, a.etag
	if len(a.compressed) > 0 {
		w.Header().Add("Vary", "Accept-Encoding")
		if acceptsGzip(r.Header.Get("Accept-Encoding")) {
			data, etag = a.compressed, a.gzipETag
			w.Header().Set("Content-Encoding", "gzip")
		}
	}
	w.Header().Set("ETag", `"`+etag+`"`)
	if typ := mime.TypeByExtension(path.Ext(r.URL.Path)); typ != "" {
		w.Header().Set("Content-Type", typ)
	}
	http.ServeContent(w, r, path.Base(r.URL.Path), time.Time{}, bytes.NewReader(data))
}
