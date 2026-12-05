package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Ограничения брендирования.
const (
	brandingTextMax  = 2000    // символов в названии/подписи/тексте
	brandingAboutMax = 20000   // символов в тексте главной страницы
	brandingLogoMax  = 1 << 20 // 1 МиБ: логотип небольшой, больше ему не нужно
	brandingHeroMax  = 8 << 20 // 8 МиБ: обложка главной
	brandingLogoMaxW = 800     // логотип уменьшается до этой ширины
	brandingHeroMaxW = 1600    // ограничение ширины при сохранении картинки
	brandingHeroMaxH = 1600    // ограничение высоты
)

// brandingView — данные формы раздела «Общие» (то, что рисует шаблон).
type brandingView struct {
	Title   string // введённые (или сохранённые) значения
	Tagline string
	About   string

	// Значения по умолчанию (подсказки в полях ввода).
	DefTitle   string
	DefTagline string
	DefAbout   string

	// Что сейчас реально показывается на сайте (с учётом умолчаний) —
	// для превью слева от формы.
	EffTitle   string
	EffTagline string
	EffAbout   string

	LogoSet    bool   // свой логотип загружен
	LogoURL    string // адрес своего логотипа (с ?v=)
	LogoH      int    // высота показываемого логотипа, px (для превью)
	LogoW      int
	HeroSet    bool
	HeroURL    string
	HeroW      int
	HeroH      int
	HeroETag   string // версия картинки главной (для сброса кэша при удалении)
	UpdatedAt  string
	TextMax    int
	AboutMax   int
	LogoMaxKB  int
	HeroMaxKB  int
	HeroMaxPx  int
	LangSample string // язык, на котором введён текст (просто для подсказки)
}

// EffectiveBranding — итоговые (показываемые) значения брендирования:
// сохранённое значение, а если оно пустое — умолчание.
type EffectiveBranding struct {
	Title   string
	Tagline string
	About   string
	LogoURL string // адрес логотипа (свой с ?v= или встроенный)
	LogoH   int    // желаемая высота, px
	HeroURL string // адрес картинки главной ('' — не показывать)
	HeroW   int
	HeroH   int
}

// brandingDir — каталог пользовательских картинок (<ConfigDir>/branding).
func (s *Server) brandingDir() (string, error) {
	dir := filepath.Join(s.cfg.ConfigDir, "branding")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

// heroPath — путь файла картинки главной страницы.
func heroPath(dir string) string { return filepath.Join(dir, "hero.img") }

// defaultsBranding возвращает встроенные значения (из i18n текущего языка).
func (s *Server) defaultsBranding(r *http.Request) (title, tagline, about string) {
	tr := s.i18n.Translator(resolveLang(r))
	return tr("app.name"), tr("app.tagline"), tr("home.intro1")
}

// effectiveBranding вычисляет показываемые значения. Вызывается на каждой
// странице (шапка/заголовок), поэтому без лишних запросов к диску: файл
// картинки главной существует ⇔ HeroUpdatedAt > 0.
func (s *Server) effectiveBranding(r *http.Request, b store.Branding) EffectiveBranding {
	defTitle, defTagline, defAbout := s.defaultsBranding(r)
	e := EffectiveBranding{
		Title:   strings.TrimSpace(b.Title),
		Tagline: strings.TrimSpace(b.Tagline),
		About:   strings.TrimSpace(b.About),
		LogoH:   brandingLogoHeight,
		LogoURL: "/static/img/logo.webp",
	}
	if e.Title == "" {
		e.Title = defTitle
	}
	if e.Tagline == "" {
		e.Tagline = defTagline
	}
	if e.About == "" {
		e.About = defAbout
	}
	// Свой логотип хранится в branding до максимальной ширины 800px.
	if b.LogoETag != "" {
		e.LogoURL = "/branding/logo?v=" + b.LogoETag
	}
	if b.HeroUpdatedAt > 0 {
		e.HeroURL = "/branding/hero?v=" + strconv.FormatInt(b.HeroUpdatedAt, 10)
		e.HeroW, e.HeroH = b.HeroW, b.HeroH
	}
	return e
}

// brandingLogoHeight — высота логотипа в шапке, px.
const brandingLogoHeight = 36

// loadBranding читает брендирование из БД (без ошибок наружу: при сбое
// отдаём пустую запись — сайт покажет умолчания).
func (s *Server) loadBranding(r *http.Request) store.Branding {
	st := s.getStore()
	if st == nil {
		return store.Branding{}
	}
	b, err := st.GetBranding(r.Context())
	if err != nil {
		s.log.Warn("branding: load", "err", err)
		return store.Branding{}
	}
	return b
}

// applyBranding добавляет в данные шаблона показываемое брендирование
// (для шапки, заголовка страницы и главной). Все страницы получают одно и
// то же — это часть каркаса.
func (s *Server) applyBranding(r *http.Request, data map[string]any) {
	b := s.loadBranding(r)
	e := s.effectiveBranding(r, b)
	data["Branding"] = e
	// Пользовательский текст главной — только его; встроенный (<T>) шаблон
	// берёт сам, поэтому флаг нужен, чтобы пустой текст не «отменял» переход
	// между ветками шаблона.
	if strings.TrimSpace(b.About) != "" {
		data["HomeAbout"] = e.About
	}
}

// brandingData наполняет раздел «Настройки → Общие».
func (s *Server) brandingData(r *http.Request, data map[string]any) {
	st := s.getStore()
	if st == nil {
		return
	}
	b := s.loadBranding(r)
	defTitle, defTagline, defAbout := s.defaultsBranding(r)
	e := s.effectiveBranding(r, b)

	v := brandingView{
		Title:      b.Title,
		Tagline:    b.Tagline,
		About:      b.About,
		DefTitle:   defTitle,
		DefTagline: defTagline,
		DefAbout:   defAbout,
		EffTitle:   e.Title,
		EffTagline: e.Tagline,
		EffAbout:   e.About,
		LogoSet:    b.LogoETag != "",
		LogoURL:    e.LogoURL,
		LogoH:      e.LogoH,
		HeroSet:    b.HeroUpdatedAt > 0,
		HeroURL:    e.HeroURL,
		HeroW:      b.HeroW,
		HeroH:      b.HeroH,
		HeroETag:   strconv.FormatInt(b.HeroUpdatedAt, 10),
		TextMax:    brandingTextMax,
		AboutMax:   brandingAboutMax,
		LogoMaxKB:  brandingLogoMax >> 10,
		HeroMaxKB:  brandingHeroMax >> 10,
		HeroMaxPx:  brandingHeroMaxW,
	}
	if t, err := time.Parse(time.RFC3339, b.UpdatedAt); err == nil {
		v.UpdatedAt = t.Local().Format("02.01.2006 15:04:05")
	}
	// Branding — показываемое (шапка, заголовок), Brand — данные формы.
	data["Brand"] = v

	// Пришли с ошибкой/сбросом — показываем введённое, а не сохранённое.
	if f := r.URL.Query().Get("flash"); f != "" {
		data["BrandFlash"] = f
	}
	if er := r.URL.Query().Get("err"); er != "" {
		data["BrandError"] = er
	}
}

// brandingBack — адрес раздела «Общие» (с якорем на нужный блок формы).
func (s *Server) brandingBack(r *http.Request, anchor string) string {
	back := "/settings?sec=general&lang=" + resolveLang(r)
	if anchor != "" {
		back += "#" + anchor
	}
	return back
}

// handleBrandingAbout сохраняет название, подпись и текст главной страницы.
// Тексты не переводятся: хранятся и показываются как есть.
func (s *Server) handleBrandingAbout(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, s.brandingBack(r, "brand"), http.StatusSeeOther)
		return
	}
	title := strings.TrimSpace(r.PostFormValue("title"))
	tagline := strings.TrimSpace(r.PostFormValue("tagline"))
	about := strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("about"), "\r\n", "\n"))

	switch {
	case len([]rune(title)) > brandingTextMax || len([]rune(tagline)) > brandingTextMax:
		s.flash(w, r, "brand", "err", "brand.err_long")
		s.redirect(w, r, s.brandingBack(r, "brand"))
		return
	case len([]rune(about)) > brandingAboutMax:
		s.flash(w, r, "brand", "err", "brand.err_about_long")
		s.redirect(w, r, s.brandingBack(r, "brand"))
		return
	case strings.ContainsAny(title, "\r\n") || strings.ContainsAny(tagline, "\r\n"):
		s.flash(w, r, "brand", "err", "brand.err_oneline")
		s.redirect(w, r, s.brandingBack(r, "brand"))
		return
	}

	u := currentUser(r)
	var by int64
	if u != nil {
		by = u.ID
	}
	if err := st.SaveBrandingTexts(r.Context(), store.Branding{
		Title: title, Tagline: tagline, About: about,
	}, by); err != nil {
		s.log.Warn("branding: save texts", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "brand"))
		return
	}
	s.logEventUser(r.Context(), u, store.EventInfo, "settings.branding", nil)
	s.flash(w, r, "brand", "ok", "brand.ok_texts")
	s.redirect(w, r, s.brandingBack(r, "brand"))
}

// handleBrandingLogo принимает свой логотип (PNG/JPEG/GIF) или удаляет его.
func (s *Server) handleBrandingLogo(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, s.brandingBack(r, "logo"), http.StatusSeeOther)
		return
	}
	if err := r.ParseMultipartForm(brandingLogoMax); err != nil {
		s.flash(w, r, "brand", "err", "brand.err_logo_big")
		s.redirect(w, r, s.brandingBack(r, "logo"))
		return
	}
	u := currentUser(r)
	var by int64
	if u != nil {
		by = u.ID
	}

	// Удаление своего логотипа — возврат к встроенному.
	if r.FormValue("delete") == "1" {
		if err := st.SetBrandingLogo(r.Context(), nil, "", "", by); err != nil {
			s.log.Warn("branding: reset logo", "err", err)
			s.flash(w, r, "brand", "err", "brand.err_save")
			s.redirect(w, r, s.brandingBack(r, "logo"))
			return
		}
		s.flash(w, r, "brand", "ok", "brand.ok_logo_reset")
		s.redirect(w, r, s.brandingBack(r, "logo"))
		return
	}

	data, typ, _, _, err := readBrandingImage(r, "logo", brandingLogoMax, brandingLogoMaxW)
	if err != nil {
		s.flash(w, r, "brand", "err", brandErrKey(err))
		s.redirect(w, r, s.brandingBack(r, "logo"))
		return
	}
	// Тег кэша — хеш содержимого: при повторной загрузке того же файла
	// браузер использует кэш, при новом — адрес меняется.
	sum := sha256.Sum256(data)
	etag := hex.EncodeToString(sum[:8])

	if err := st.SetBrandingLogo(r.Context(), data, typ, etag, by); err != nil {
		s.log.Warn("branding: set logo", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "logo"))
		return
	}
	s.logEventUser(r.Context(), u, store.EventInfo, "settings.branding.logo", nil)
	s.flash(w, r, "brand", "ok", "brand.ok_logo")
	s.redirect(w, r, s.brandingBack(r, "logo"))
}

// handleBrandingHero принимает картинку главной страницы или удаляет её.
func (s *Server) handleBrandingHero(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, s.brandingBack(r, "hero"), http.StatusSeeOther)
		return
	}
	if err := r.ParseMultipartForm(brandingHeroMax); err != nil {
		s.flash(w, r, "brand", "err", "brand.err_hero_big")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}
	u := currentUser(r)
	var by int64
	if u != nil {
		by = u.ID
	}
	dir, err := s.brandingDir()
	if err != nil {
		s.log.Warn("branding: dir", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}

	// Удаление — к встроенной картинке.
	if r.FormValue("delete") == "1" {
		_ = os.Remove(heroPath(dir))
		if err := st.SetBrandingHero(r.Context(), 0, 0, 0, by); err != nil {
			s.log.Warn("branding: reset hero", "err", err)
			s.flash(w, r, "brand", "err", "brand.err_save")
			s.redirect(w, r, s.brandingBack(r, "hero"))
			return
		}
		s.flash(w, r, "brand", "ok", "brand.ok_hero_reset")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}

	data, _, pw, ph, err := readBrandingImage(r, "hero", brandingHeroMax, brandingHeroMaxW)
	if err != nil {
		s.flash(w, r, "brand", "err", brandErrKey(err))
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}
	// Пишем во временный файл и переименовываем: читатели видят либо старую,
	// либо новую картинку целиком.
	dst := heroPath(dir)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		s.log.Warn("branding: hero write", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		s.log.Warn("branding: hero rename", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}
	if err := st.SetBrandingHero(r.Context(), time.Now().UnixMilli(), pw, ph, by); err != nil {
		s.log.Warn("branding: set hero", "err", err)
		s.flash(w, r, "brand", "err", "brand.err_save")
		s.redirect(w, r, s.brandingBack(r, "hero"))
		return
	}
	s.logEventUser(r.Context(), u, store.EventInfo, "settings.branding.hero", nil)
	s.flash(w, r, "brand", "ok", "brand.ok_hero")
	s.redirect(w, r, s.brandingBack(r, "hero"))
}

// Ошибки чтения изображения брендирования.
var (
	errImageNone   = errors.New("no file")
	errImageFormat = errors.New("bad format")
	errImageSize   = errors.New("too large")
)

// brandErrKey — ключ i18n для ошибки загрузки картинки.
func brandErrKey(err error) string {
	switch {
	case errors.Is(err, errImageNone):
		return "brand.err_img_none"
	case errors.Is(err, errImageSize):
		return "brand.err_img_big"
	default:
		return "brand.err_img_format"
	}
}

// readBrandingImage читает файл из multipart-формы, проверяет, что это
// картинка поддерживаемого формата, и (если maxW > 0) уменьшает её.
// Возвращает байты готового к сохранению изображения, MIME-тип и размеры.
func readBrandingImage(r *http.Request, field string, maxBytes int64, maxW int) ([]byte, string, int, int, error) {
	file, _, err := r.FormFile(field)
	if err != nil {
		return nil, "", 0, 0, errImageNone
	}
	defer file.Close()

	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, "", 0, 0, errImageFormat
	}
	if int64(len(raw)) > maxBytes {
		return nil, "", 0, 0, errImageSize
	}
	img, format, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, "", 0, 0, errImageFormat
	}
	mime := imageMIME(format)
	if mime == "" {
		return nil, "", 0, 0, errImageFormat
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil, "", 0, 0, errImageFormat
	}

	// Уменьшение — чтобы картинка главной не тянула мегабайты. Ограничение
	// по ширине: как правило, логотип и обложка шире, чем выше. Пропорции
	// сохраняются.
	if maxW > 0 && w > maxW {
		nh := h * maxW / w
		if nh < 1 {
			nh = 1
		}
		img = scaleImage(img, maxW, nh)
		w, h = maxW, nh
	}
	if maxW > 0 && h > brandingHeroMaxH {
		nw := w * brandingHeroMaxH / h
		if nw < 1 {
			nw = 1
		}
		img = scaleImage(img, nw, brandingHeroMaxH)
		w, h = nw, brandingHeroMaxH
	}
	out, mime, err := encodeBrandingImage(img, mime)
	if err != nil {
		return nil, "", 0, 0, errImageFormat
	}
	return out, mime, w, h, nil
}

// encodeBrandingImage перекодирует изображение: PNG и GIF (в т.ч. с
// прозрачностью, важной для логотипа) сохраняются без потерь, остальное
// (JPEG) — с высоким качеством. Возвращает байты и итоговый MIME-тип.
func encodeBrandingImage(img image.Image, mime string) ([]byte, string, error) {
	var buf bytes.Buffer
	switch mime {
	case "image/png":
		if err := png.Encode(&buf, img); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/png", nil
	case "image/gif":
		if err := gif.Encode(&buf, img, nil); err != nil {
			// GIF-кодировщик не любит RGBA — падаем в PNG с альфой.
			buf.Reset()
			if err := png.Encode(&buf, img); err != nil {
				return nil, "", err
			}
			return buf.Bytes(), "image/png", nil
		}
		return buf.Bytes(), "image/gif", nil
	default:
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
			return nil, "", err
		}
		return buf.Bytes(), "image/jpeg", nil
	}
}

// imageMIME — MIME-тип поддерживаемых форматов декодирования.
func imageMIME(format string) string {
	switch format {
	case "png":
		return "image/png"
	case "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	}
	return ""
}

// scaleImage — простое билинейное уменьшение изображения до w×h.
func scaleImage(src image.Image, w, h int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		fy := float64(y) * float64(sh) / float64(h)
		y0 := int(fy)
		if y0 >= sh {
			y0 = sh - 1
		}
		for x := 0; x < w; x++ {
			fx := float64(x) * float64(sw) / float64(w)
			x0 := int(fx)
			if x0 >= sw {
				x0 = sw - 1
			}
			dst.Set(x, y, src.At(b.Min.X+x0, b.Min.Y+y0))
		}
	}
	return dst
}

// handleBrandingLogoServe отдаёт загруженный логотип. Публичный: логотип
// виден в шапке любой страницы, в т.ч. до входа. Кэш долгий — адрес содержит
// версию (?v=<etag>), поэтому новый логотип сразу получает новый адрес.
func (s *Server) handleBrandingLogoServe(w http.ResponseWriter, r *http.Request) {
	st := s.getStore()
	if st == nil {
		http.NotFound(w, r)
		return
	}
	data, typ, err := st.BrandingLogo(r.Context())
	if err != nil || len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	if typ == "" {
		typ = "image/png"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	_, _ = w.Write(data)
}

// handleBrandingHeroServe отдаёт картинку главной страницы.
func (s *Server) handleBrandingHeroServe(w http.ResponseWriter, r *http.Request) {
	dir, err := s.brandingDir()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(heroPath(dir))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		// Content-Type по расширению не определить (файл hero.img) — смотрим
		// первые байты и отдаём с длинным кэшем: адрес содержит версию.
		if sniff, err := readHead(f, 512); err == nil {
			if typ := detectImageMIME(sniff); typ != "" {
				w.Header().Set("Content-Type", typ)
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
			_, _ = w.Write(sniff)
			_, _ = io.Copy(w, f)
			return
		}
	}
	http.ServeContent(w, r, "hero.img", time.Time{}, f)
}

// readHead читает первые n байт, оставляя позицию на прежнем месте.
func readHead(f *os.File, n int) ([]byte, error) {
	buf := make([]byte, n)
	k, err := f.Read(buf)
	if err != nil && k == 0 {
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return buf[:k], nil
}

// detectImageMIME — MIME-тип по сигнатуре файла.
func detectImageMIME(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case bytes.HasPrefix(b, []byte("GIF8")):
		return "image/gif"
	case bytes.HasPrefix(b, []byte("RIFF")) && len(b) > 12 && string(b[8:12]) == "WEBP":
		return "image/webp"
	}
	return ""
}
