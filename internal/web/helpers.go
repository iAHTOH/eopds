package web

import (
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/platform/config"
	"github.com/iAHTOH/eopds/internal/store"
)

func goVersion() string { return runtime.Version() }

func itoa(n int) string { return strconv.Itoa(n) }

// div2 переводит оценку в шкале 0..10 в звёзды 0..5 (половинки).
func div2(score int) float64 { return float64(score) / 2.0 }

// seq возвращает срез [1..n] — для циклов в шаблонах (range seq 5).
func seq(n int) []int {
	out := make([]int, 0, n)
	for i := 1; i <= n; i++ {
		out = append(out, i)
	}
	return out
}

func mul2(n int) int { return n * 2 }

// plural возвращает число с формой слова по правилам языка: ключи
// <base>_one, <base>_few, <base>_many (в английском формы _few нет).
// Русский: 1 раздел, 2 раздела, 5 разделов.
func plural(tr func(string) string, lang string) func(int, string) string {
	return func(n int, base string) string {
		form := "_many"
		switch lang {
		case "ru":
			switch {
			case n%10 == 1 && n%100 != 11:
				form = "_one"
			case n%10 >= 2 && n%10 <= 4 && (n%100 < 10 || n%100 >= 20):
				form = "_few"
			}
		default:
			if n == 1 {
				form = "_one"
			}
		}
		word := tr(base + form)
		if word == base+form {
			// Формы нет в переводах — берём общую.
			word = tr(base + "_many")
		}
		return strconv.Itoa(n) + " " + word
	}
}

func itoa64(n int64) string { return strconv.FormatInt(n, 10) }

func atoi(s string, def int) int {
	if s == "" {
		return def
	}
	if v, err := strconv.Atoi(s); err == nil {
		return v
	}
	return def
}

// defaultSQLitePath — путь к файлу SQLite по умолчанию (/config/eopds.db).
func defaultSQLitePath(cfg config.Config) string {
	if cfg.DBPath != "" {
		return cfg.DBPath
	}
	return filepath.Join(cfg.ConfigDir, "eopds.db")
}

// resolveTheme определяет активную тему: ?theme=<name>, cookie или "dark".
func resolveTheme(r *http.Request) string {
	if t := r.URL.Query().Get("theme"); isKnownTheme(t) {
		return t
	}
	if c, err := r.Cookie("theme"); err == nil && isKnownTheme(c.Value) {
		return c.Value
	}
	return "dark"
}

// resolveLang определяет язык: ?lang=, cookie, Accept-Language, иначе "en".
func resolveLang(r *http.Request) string {
	// ?lang= трактуем как локаль интерфейса только если это известный
	// языковой код (ru/en). Числовые значения (0..9) — это фильтр БД
	// (язык книг), их здесь игнорируем, иначе в подменю «Кириллица»
	// переключался бы язык сайта.
	if l := r.URL.Query().Get("lang"); isUILang(l) {
		return l
	}
	if c, err := r.Cookie("lang"); err == nil && c.Value != "" {
		return c.Value
	}
	// Accept-Language: берём первый тег с точностью до "xx".
	if al := r.Header.Get("Accept-Language"); al != "" {
		first := strings.SplitN(al, ",", 2)[0]
		first = strings.TrimSpace(strings.SplitN(first, ";", 2)[0])
		if i := strings.IndexAny(first, "-_"); i > 0 {
			first = first[:i]
		}
		if first != "" {
			return first
		}
	}
	return "en"
}

// isUILang проверяет, что значение ?lang= — код языка интерфейса (ru/en),
// а не числовой фильтр БД (0..9).
func isUILang(v string) bool {
	switch v {
	case "ru", "en":
		return true
	default:
		return false
	}
}

func langName(code string) string {
	switch code {
	case "ru":
		return "Русский"
	case "en":
		return "English"
	default:
		return code
	}
}

func langCode(code string) string {
	if i := strings.IndexAny(code, "-_"); i > 0 {
		code = code[:i]
	}
	return strings.ToUpper(code)
}

func roleName(role string) string {
	switch role {
	case "admin":
		return "Admin"
	case "moderator":
		return "Moderator"
	case "reader":
		return "Reader"
	default:
		return role
	}
}

// isKnownTheme проверяет, что тема существует (theme-<name>.css).
func isKnownTheme(name string) bool {
	switch name {
	case "dark", "light":
		return true
	default:
		return false
	}
}

// loggerAdapter приводит *slog.Logger к интерфейсу migrate.Logger.
type loggerAdapter struct{ l *slog.Logger }

func (a loggerAdapter) Infof(module, format string, args ...any) {
	a.l.Info(module + ": " + fmt.Sprintf(format, args...))
}

func (a loggerAdapter) Warnf(module, format string, args ...any) {
	a.l.Warn(module + ": " + fmt.Sprintf(format, args...))
}

func (a loggerAdapter) Debugf(module, format string, args ...any) {
	a.l.Debug(module + ": " + fmt.Sprintf(format, args...))
}

func LoggerAdapter(l *slog.Logger) loggerAdapter { return loggerAdapter{l: l} }

// kb переводит байты в килобайты (округление вниз).
func kb(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return n / 1024
}

// splitParas разбивает пользовательский текст на абзацы по пустым строкам
// (для текста главной страницы: HTML не разрешён, строки экранируются).
func splitParas(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.Join(cur, "\n"))
			cur = cur[:0]
		}
	}
	for _, line := range strings.Split(s, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()
	if len(out) == 0 && strings.TrimSpace(s) != "" {
		return []string{strings.TrimSpace(s)}
	}
	return out
}

func trimText(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// resolveThemeFor — тема с учётом предпочтения пользователя, если cookie нет.
// Приоритет: ?theme= > cookie > pref_theme пользователя > "dark".
func resolveThemeFor(r *http.Request, u *store.User) string {
	if t := r.URL.Query().Get("theme"); isKnownTheme(t) {
		return t
	}
	if c, err := r.Cookie("theme"); err == nil && isKnownTheme(c.Value) {
		return c.Value
	}
	if u != nil && isKnownTheme(u.PrefTheme) {
		return u.PrefTheme
	}
	return resolveTheme(r)
}

// resolveLangFor — язык с учётом предпочтения пользователя, если cookie нет.
// Приоритет: ?lang= > cookie > pref_lang > Accept-Language > "en".
func resolveLangFor(r *http.Request, u *store.User) string {
	if l := r.URL.Query().Get("lang"); isUILang(l) {
		return l
	}
	if c, err := r.Cookie("lang"); err == nil && c.Value != "" {
		return c.Value
	}
	if u != nil && isUILang(u.PrefLang) {
		return u.PrefLang
	}
	return resolveLang(r)
}

// langForMail — язык письма для пользователя: выбирается по его языку
// интерфейса. Если явного предпочтения нет и нет языка запроса/браузера,
// используется письмо-язык по умолчанию (mail.Lang("") = "en").
//
// Приоритет: pref_lang пользователя > ?lang= > cookie lang > Accept-Language.
// Так письмо приходит на том же языке, что и интерфейс, в котором
// пользователь его запросил; пустой pref_lang не отменяет выбор интерфейса.
func langForMail(r *http.Request, u *store.User) string {
	if u != nil && isUILang(u.PrefLang) {
		return mail.Lang(u.PrefLang)
	}
	if r != nil {
		if l := r.URL.Query().Get("lang"); isUILang(l) {
			return mail.Lang(l)
		}
		if c, err := r.Cookie("lang"); err == nil && c.Value != "" {
			return mail.Lang(c.Value)
		}
		return mail.Lang(resolveLang(r))
	}
	return mail.Lang("")
}

// humanBytes переводит байты в «12,3 МБ» для показа в интерфейсе.
//
// Отдельно от kb(): тот округляет до целых КБ и на маленьких значениях
// даёт «0 КБ», что рядом с кнопкой очистки выглядит как поломка.
func humanBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	const (
		kb = 1024
		mb = 1024 * kb
		gb = 1024 * mb
	)
	switch {
	case n >= gb:
		return strconv.FormatFloat(float64(n)/float64(gb), 'f', 2, 64) + " ГБ"
	case n >= mb:
		return strconv.FormatFloat(float64(n)/float64(mb), 'f', 1, 64) + " МБ"
	case n >= kb:
		return strconv.FormatInt(n/kb, 10) + " КБ"
	default:
		return strconv.FormatInt(n, 10) + " Б"
	}
}
