package web

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// postMultipart выполняет POST multipart/form-data (файл + поля) с CSRF-токеном.
func postMultipart(t *testing.T, srv *Server, target, field, filename string,
	content []byte, fields url.Values) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, vs := range fields {
		for _, v := range vs {
			_ = mw.WriteField(k, v)
		}
	}
	if field != "" {
		fw, err := mw.CreateFormFile(field, filename)
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatalf("write form file: %v", err)
		}
	}
	_ = mw.Close()

	r := httptest.NewRequest(http.MethodPost, target, &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	// Файловые формы тоже требуют сессию root и CSRF-токен этой сессии.
	tok, sess, csrfC := adminSession(t, srv)
	r.Header.Set(csrfHeaderName, tok)
	r.AddCookie(csrfC)
	r.AddCookie(sess)
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	return w
}

// loginCookies — cookie сессии root после входа (без CSRF).
func loginCookies(t *testing.T, srv *Server) []*http.Cookie {
	t.Helper()
	tok := getCSRF(t, srv, "/login", nil)
	r := httptest.NewRequest(http.MethodPost, "/login",
		strings.NewReader(url.Values{"username": {"root"}, "password": {"password"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(csrfHeaderName, tok)
	r.AddCookie(csrfCookieHTTP(tok))
	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("login: %d %s", w.Code, w.Body.String())
	}
	return w.Result().Cookies()
}

// adminSession — CSRF-токен и cookie сессии root для POST-форм.
func adminSession(t *testing.T, srv *Server) (string, *http.Cookie, *http.Cookie) {
	t.Helper()
	var sess *http.Cookie
	for _, c := range loginCookies(t, srv) {
		if c.Name == sessionCookie {
			sess = c
		}
	}
	if sess == nil {
		t.Fatal("нет cookie сессии после входа")
	}
	w := doWithCookies(t, srv, http.MethodGet, "/settings?sec=general", nil, nil, sess)
	tok := csrfFromResp(t, w)
	var csrfC *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == csrfCookieName {
			csrfC = c
		}
	}
	if csrfC == nil {
		t.Fatal("нет cookie CSRF")
	}
	return tok, sess, csrfC
}

func pngBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 200, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestUploadImageResolutionLimits(t *testing.T) {
	srv, _ := newTestServer(t)
	srv.cfg.ConfigDir = t.TempDir()

	// Заголовка хватает для DecodeConfig, но без кадра Decode вернёт ошибку
	// формата. Превышение площади должно обнаружиться раньше этой ошибки.
	gifHeader := func(w, h uint16) []byte {
		header := binary.LittleEndian.AppendUint16([]byte("GIF89a"), w)
		header = binary.LittleEndian.AppendUint16(header, h)
		return append(header, 0, 0, 0)
	}
	for _, tc := range []struct {
		name, path, field string
		data              []byte
		page, kind, key   string
	}{
		{"width", "/settings/profile/avatar", "avatar", pngBytes(t, 4097, 1), "profile", "err", "profile.err_avatar_big"},
		{"height", "/settings/general/logo", "logo", pngBytes(t, 1, 4097), "brand", "err", "brand.err_img_big"},
		{"pixels", "/settings/general/hero", "hero", gifHeader(4001, 4000), "brand", "err", "brand.err_img_big"},
		{"pixel-boundary", "/settings/general/hero", "hero", gifHeader(4000, 4000), "brand", "err", "brand.err_img_format"},
		{"side-boundary", "/settings/profile/avatar", "avatar", pngBytes(t, 4096, 1), "profile", "ok", "profile.ok_avatar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postMultipart(t, srv, tc.path, tc.field, "upload", tc.data, nil)
			if w.Code != http.StatusSeeOther || !hasFlash(w.Result(), tc.page, tc.kind, tc.key) {
				t.Fatalf("HTTP %d, ожидалось сообщение %s", w.Code, tc.key)
			}
		})
	}
}

// Тексты администратора сохраняются без перевода и сразу видны на главной.
func TestBrandingTextsSaved(t *testing.T) {
	srv, st := newTestServer(t)
	// Запросы идут без cookie языка → интерфейс английский, умолчания тоже.
	tr := srv.i18n.Translator("en")
	if w := do(t, srv, http.MethodGet, "/", nil, nil); w.Code != http.StatusOK {
		t.Fatalf("GET /: %d", w.Code)
	}

	// Через форму: сессия root + CSRF-токен (POST без cookie уходит в /login).
	tok, cookie, csrfC := adminSession(t, srv)
	w := doWithCookies(t, srv, http.MethodPost, "/settings/general", url.Values{
		"title":   {"Библиотека Васи Пупкина"},
		"tagline": {"Книги на все времена"},
		"about":   {"Первый абзац.\n\nВторой абзац с текстом."},
	}, csrfHdr(tok), cookie, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST /settings/general: %d %s", w.Code, w.Body.String())
	}

	b, err := st.GetBranding(context.Background())
	if err != nil {
		t.Fatalf("get branding: %v", err)
	}
	if b.Title != "Библиотека Васи Пупкина" || !strings.Contains(b.About, "Второй абзац") {
		t.Fatalf("тексты не сохранились: %+v", b)
	}

	// Заголовок страницы и шапка показывают пользовательское название,
	// текст главной — пользовательский (абзацы раздельно).
	page := do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	if !strings.Contains(page, "<title>Библиотека Васи Пупкина</title>") {
		t.Fatal("в <title> нет пользовательского названия")
	}
	if !strings.Contains(page, "Второй абзац с текстом.") ||
		strings.Contains(page, tr("home.intro1")) {
		t.Fatal("на главной должен быть пользовательский текст вместо встроенного")
	}

	// Очистка полей возвращает умолчания (встроенное название).
	w = doWithCookies(t, srv, http.MethodPost, "/settings/general", url.Values{
		"title": {""}, "tagline": {""}, "about": {""},
	}, csrfHdr(tok), cookie, csrfC)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("POST reset: %d", w.Code)
	}
	page = do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	if !strings.Contains(page, "<title>"+tr("app.name")+"</title>") {
		t.Fatal("после очистки должно вернуться встроенное название")
	}
	if !strings.Contains(page, tr("home.intro1")) {
		i := strings.Index(page, "home-about")
		if i < 0 {
			i = strings.Index(page, "card")
		}
		t.Fatalf("после очистки должен вернуться встроенный текст главной: %q", page[i:i+200])
	}
}

func TestBrandingLogoUpload(t *testing.T) {
	srv, st := newTestServer(t)
	png := pngBytes(t, 40, 20)

	w := postMultipart(t, srv, "/settings/general/logo", "logo", "logo.png", png, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("upload logo: %d %s", w.Code, w.Body.String())
	}
	b, err := st.GetBranding(context.Background())
	if err != nil {
		t.Fatalf("get branding: %v", err)
	}
	if b.LogoETag == "" || b.LogoType != "image/png" {
		t.Fatalf("логотип не сохранён: %+v", b)
	}

	// Шапка ссылается на свой логотип с версией.
	page := do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	if !strings.Contains(page, "/branding/logo?v="+b.LogoETag) {
		t.Fatal("шапка не ссылается на загруженный логотип")
	}
	// Сам файл отдаётся публично с правильным типом.
	w2 := do(t, srv, http.MethodGet, "/branding/logo", nil, nil)
	if w2.Code != http.StatusOK || w2.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("serve logo: %d %q", w2.Code, w2.Header().Get("Content-Type"))
	}

	// Сброс — снова встроенный логотип.
	if w := postMultipart(t, srv, "/settings/general/logo", "", "", nil,
		url.Values{"delete": {"1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("reset logo: %d", w.Code)
	}
	b, _ = st.GetBranding(context.Background())
	if b.LogoETag != "" {
		t.Fatal("после сброса логотип не должен быть задан")
	}
	page = do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	if !strings.Contains(page, "/static/img/logo.webp") {
		t.Fatal("после сброса должен показываться встроенный логотип")
	}
}

func TestBrandingHeroUpload(t *testing.T) {
	srv, st := newTestServer(t)
	wide := pngBytes(t, brandingHeroMaxW*2, 400) // шире лимита → уменьшается

	w := postMultipart(t, srv, "/settings/general/hero", "hero", "hero.png", wide, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("upload hero: %d %s", w.Code, w.Body.String())
	}
	b, err := st.GetBranding(context.Background())
	if err != nil {
		t.Fatalf("get branding: %v", err)
	}
	if b.HeroUpdatedAt == 0 || b.HeroW != brandingHeroMaxW {
		t.Fatalf("картинка не сохранена/не уменьшена: %+v", b)
	}
	if b.HeroH != 400*brandingHeroMaxW/(brandingHeroMaxW*2) {
		t.Fatalf("неверные пропорции: %dx%d", b.HeroW, b.HeroH)
	}

	// Главная показывает свою картинку с версией, файл отдаётся (PNG).
	page := do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	urlHero := "/branding/hero?v=" + strconv.FormatInt(b.HeroUpdatedAt, 10)
	if !strings.Contains(page, urlHero) {
		t.Fatal("на главной нет загруженной картинки")
	}
	w2 := do(t, srv, http.MethodGet, "/branding/hero", nil, nil)
	if w2.Code != http.StatusOK || w2.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("serve hero: %d %q", w2.Code, w2.Header().Get("Content-Type"))
	}

	// Сброс — встроенная картинка.
	if w := postMultipart(t, srv, "/settings/general/hero", "", "", nil,
		url.Values{"delete": {"1"}}); w.Code != http.StatusSeeOther {
		t.Fatalf("reset hero: %d", w.Code)
	}
	b, _ = st.GetBranding(context.Background())
	if b.HeroUpdatedAt != 0 {
		t.Fatal("после сброса картинка не должна быть задана")
	}
	page = do(t, srv, http.MethodGet, "/", nil, nil).Body.String()
	if !strings.Contains(page, "/static/img/eopds_homelib.webp") {
		t.Fatal("после сброса должна показываться встроенная картинка")
	}
}

// Hero-файл отдаётся без дублирования первых байт и с корректным Content-Length.
func TestBrandingHeroServedWithoutDuplicatedHeader(t *testing.T) {
	srv, _ := newTestServer(t)
	img := pngBytes(t, 120, 60)
	w := postMultipart(t, srv, "/settings/general/hero", "hero", "hero.png", img, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("upload hero: %d %s", w.Code, w.Body.String())
	}
	want, err := os.ReadFile(heroPath(filepath.Join(srv.cfg.ConfigDir, "branding")))
	if err != nil {
		t.Fatalf("read stored hero: %v", err)
	}
	resp := do(t, srv, http.MethodGet, "/branding/hero", nil, nil)
	if resp.Code != http.StatusOK {
		t.Fatalf("GET /branding/hero: %d", resp.Code)
	}
	got := resp.Body.Bytes()
	if !bytes.Equal(got, want) {
		t.Fatalf("тело ответа не совпадает с файлом: got %d байт, want %d", len(got), len(want))
	}
	if cl := resp.Header().Get("Content-Length"); cl != strconv.Itoa(len(want)) {
		t.Fatalf("Content-Length = %q, want %d", cl, len(want))
	}
	if _, err := png.DecodeConfig(bytes.NewReader(got)); err != nil {
		t.Fatalf("ответ не является корректным PNG: %v", err)
	}
}

func TestBrandingRejectsBadInput(t *testing.T) {
	srv, st := newTestServer(t)

	// Не изображение.
	w := postMultipart(t, srv, "/settings/general/logo", "logo", "x.txt",
		[]byte("not an image"), nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("upload без картинки: %d", w.Code)
	}
	if !hasFlash(w.Result(), "brand", "err", "brand.err_img_format") {
		t.Fatalf("ожидалась ошибка формата, cookies: %v", w.Result().Cookies())
	}

	// Слишком длинное название (лимит brandingTextMax рун).
	tok, cookie, csrfC := adminSession(t, srv)
	long := strings.Repeat("я", brandingTextMax+1)
	w = doWithCookies(t, srv, http.MethodPost, "/settings/general", url.Values{
		"title": {long},
	}, csrfHdr(tok), cookie, csrfC)
	if !hasFlash(w.Result(), "brand", "err", "brand.err_long") {
		t.Fatalf("ожидалась ошибка длины, cookies: %v", w.Result().Cookies())
	}
	b, _ := st.GetBranding(context.Background())
	if b.Title != "" {
		t.Fatal("слишком длинное название не должно сохраняться")
	}

	// Название в две строки недопустимо.
	w = doWithCookies(t, srv, http.MethodPost, "/settings/general", url.Values{
		"title": {"строка1\nстрока2"},
	}, csrfHdr(tok), cookie, csrfC)
	if !hasFlash(w.Result(), "brand", "err", "brand.err_oneline") {
		t.Fatalf("ожидалась ошибка «в одну строку», cookies: %v", w.Result().Cookies())
	}
}
