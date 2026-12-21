package web

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStaticAssetCachingAndCompression(t *testing.T) {
	path := "/static/css/base.css?v=" + assetVersion()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.Header.Set("Accept-Encoding", "br, gzip")
	w := httptest.NewRecorder()
	serveStatic(w, request)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("compressed asset: status %d, headers %v", w.Code, w.Header())
	}
	etag := w.Header().Get("ETag")
	reader, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	body, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(body, assets.files["/static/css/base.css"].data) {
		t.Fatal("compressed asset did not decode to original bytes")
	}
	request.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	serveStatic(w, request)
	if w.Code != http.StatusNotModified || w.Body.Len() != 0 {
		t.Fatalf("conditional request: %d", w.Code)
	}
	request = httptest.NewRequest(http.MethodGet, "/static/css/base.css?v=old", nil)
	request.Header.Set("Accept-Encoding", "gzip;q=0, *;q=1")
	w = httptest.NewRecorder()
	serveStatic(w, request)
	if w.Header().Get("Content-Encoding") != "" || w.Header().Get("ETag") == etag || strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("unversioned identity asset: %v", w.Header())
	}
}
