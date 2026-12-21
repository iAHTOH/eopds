package web

import (
	"bytes"
	"html/template"
	"net/http"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/internal/platform/i18n"
	"github.com/iAHTOH/eopds/internal/store"
)

// readerSpeechHTML рендерит страницу читалки в тесте. T возвращает ключ
// перевода, поэтому в проверках ищем сами ключи lib.tts_*.
func readerSpeechHTML(t *testing.T, kind, lang string) string {
	t.Helper()
	tmpl := template.New("reader").Funcs(addCSRF(template.FuncMap{
		"T":        func(k string) string { return k },
		"langName": langName,
		"langCode": langCode,
		"roleName": roleName,
		"kb":       func(n int64) string { return "0" },
		"trim":     func(s string, n int) string { return s },
		"initial":  greetingInitial,
	}))
	if _, err := tmpl.ParseFS(templatesFS,
		"templates/layout.html", "templates/chrome.html", "templates/reader.html"); err != nil {
		t.Fatalf("parse: %v", err)
	}
	data := map[string]any{
		"Book":         store.LibraryBook{ID: 42, Title: "Книга", Format: kind, Lang: lang},
		"ReaderMode":   true,
		"ReaderKind":   kind,
		"StartPercent": 12.5,
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		t.Fatalf("execute: %v", err)
	}
	return buf.String()
}

// attrInTag проверяет, что у элемента с заданным id есть нужный атрибут.
func attrInTag(html, id, attr string) bool {
	return strings.Contains(tagWithID(html, id), attr)
}

// tagWithID возвращает тег элемента с заданным id целиком.
func tagWithID(html, id string) string {
	i := strings.Index(html, `id="`+id+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndexByte(html[:i], '<')
	end := strings.IndexByte(html[i:], '>')
	if start < 0 || end < 0 {
		return ""
	}
	return html[start : i+end+1]
}

// TestReaderSpeechControlsForFB2: в панели читалки FB2 должна появиться
// кнопка «Слушать», остановка и компактное меню выбора голоса и скорости,
// а страница обязана подключить скрипт озвучки и передать язык книги для
// подбора голоса.
func TestReaderSpeechControlsForFB2(t *testing.T) {
	html := readerSpeechHTML(t, "fb2", "ru")

	for _, want := range []string{
		`id="tts-toggle"`,
		`id="tts-stop"`,
		`id="tts-voice"`,
		`id="tts-rate"`,
		`id="tts-message"`,
		`<script type="module" src="/static/js/reader-speech.js?v=` + assetVersion() + `"`,
		// Подписи и сообщения берутся из переводов, а не пишутся в скрипте.
		`lib.tts_play`,
		`lib.tts_pause`,
		`lib.tts_resume`,
		`lib.tts_stop`,
		`lib.tts_voice`,
		`lib.tts_rate`,
		`lib.tts_settings`,
		`lib.tts_no_voice`,
		`lib.tts_unsupported`,
		`lib.tts_network`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("в читалке FB2 нет %q", want)
		}
	}
	// Язык книги нужен для подбора голоса, а сообщения для JS передаются
	// через data-атрибуты: скрипт не знает про серверные переводы.
	for _, attr := range []string{
		`data-lang="ru"`,
		`data-tts-no-voice="lib.tts_no_voice"`,
		`data-tts-unsupported="lib.tts_unsupported"`,
		`data-tts-network="lib.tts_network"`,
		`data-tts-local="lib.tts_local"`,
	} {
		if !attrInTag(html, "reader-body", attr) {
			t.Fatalf("у #reader-body нет %q", attr)
		}
	}
	// Ручной переход на другую страницу должен сообщать скрипту озвучки,
	// что пора остановиться: иначе голос читает старую страницу.
	if !strings.Contains(html, "reader:page") {
		t.Fatal("читалка FB2 не сообщает о ручной смене страницы (reader:page)")
	}
	// Скорость должна выбираться из готовых значений или ползунком.
	rateTag := tagWithID(html, "tts-rate")
	if rateTag == "" {
		t.Fatal("нет выбора скорости")
	}
	if !strings.Contains(rateTag, `type="range"`) && !strings.Contains(rateTag, "<select") {
		t.Fatalf("выбор скорости должен быть ползунком или списком: %q", rateTag)
	}
}

// TestReaderSpeechHiddenForDocuments: этап 1 — только FB2. Для PDF, DjVu и
// EPUB кнопок озвучки и её скрипта на странице быть не должно.
func TestReaderSpeechHiddenForDocuments(t *testing.T) {
	for _, kind := range []string{"pdf", "djvu", "epub"} {
		html := readerSpeechHTML(t, kind, "ru")
		for _, bad := range []string{`id="tts-toggle"`, `id="tts-voice"`, "reader-speech.js", "reader:page"} {
			if strings.Contains(html, bad) {
				t.Fatalf("%s: в читалке документа не должно быть %q", kind, bad)
			}
		}
	}
}

// TestReaderSpeechScriptRequirements: сам скрипт озвучки должен уметь всё,
// что требуется этапом 1: Web Speech API, поздняя загрузка голосов,
// предпочтение локальных, запоминание настроек, пауза/продолжение,
// подсветка и прокрутка за текущим абзацем, деление длинных абзацев.
func TestReaderSpeechScriptRequirements(t *testing.T) {
	src, err := staticFS.ReadFile("static/js/reader-speech.js")
	if err != nil {
		t.Fatalf("нет static/js/reader-speech.js: %v", err)
	}
	script := string(src)

	for _, want := range []string{
		"speechSynthesis", // Web Speech API
		"SpeechSynthesisUtterance",
		"getVoices",
		"voiceschanged", // список голосов приходит позже
		"localService",  // предпочитать локальные голоса
		"localStorage",  // голос и скорость запоминаются на устройстве
		"pause()",
		"resume()",
		"cancel()",
		"scrollIntoView",        // прокрутка читалки за текущим абзацем
		"tts-active",            // подсветка текущего абзаца
		"getBoundingClientRect", // старт с первого видимого абзаца
		"reader:page",           // остановка при ручной смене страницы
		"splitSentences",        // деление длинного абзаца по предложениям
		"onend",                 // переход к следующему фрагменту
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("reader-speech.js: нет %q", want)
		}
	}
	// Ручная прокрутка страницы и уход из читалки тоже останавливают озвучку.
	for _, want := range []string{"'scroll'", "'pagehide'"} {
		if !strings.Contains(script, want) {
			t.Fatalf("reader-speech.js не слушает %s", want)
		}
	}
}

// TestReaderSpeechScriptServed: скрипт отдаётся веб-сервером и кешируется
// как остальные статические файлы.
func TestReaderSpeechScriptServed(t *testing.T) {
	srv, _ := newTestServer(t)
	path := "/static/js/reader-speech.js?v=" + assetVersion()
	w := do(t, srv, http.MethodGet, path, nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("%s: %d", path, w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("%s: Content-Type %q", path, ct)
	}
	if !strings.Contains(w.Body.String(), "speechSynthesis") {
		t.Fatalf("%s: отдано не содержимое скрипта озвучки", path)
	}
}

// TestReaderSpeechTranslations: ключи озвучки должны быть переведены на все
// языки интерфейса, иначе читатель увидит сырой ключ lib.tts_*.
func TestReaderSpeechTranslations(t *testing.T) {
	bundle, err := i18n.Load()
	if err != nil {
		t.Fatalf("i18n: %v", err)
	}
	keys := []string{
		"lib.tts_play", "lib.tts_pause", "lib.tts_resume", "lib.tts_stop",
		"lib.tts_voice", "lib.tts_rate", "lib.tts_settings",
		"lib.tts_no_voice", "lib.tts_unsupported", "lib.tts_network", "lib.tts_local",
	}
	for _, lang := range bundle.Languages() {
		tr := bundle.Translator(lang)
		for _, key := range keys {
			if got := tr(key); got == key || strings.TrimSpace(got) == "" {
				t.Errorf("%s: нет перевода ключа %s", lang, key)
			}
		}
	}
}
