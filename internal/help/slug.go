package help

import (
	"strings"
	"unicode"
)

// translit — таблица русских букв для слагов адресов /help.
// Слаги латиницей, поэтому ссылка из настроек читается и переносится
// в мессенджеры без процентного кодирования.
var translit = map[rune]string{
	'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e",
	'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m",
	'н': "n", 'о': "o", 'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u",
	'ф': "f", 'х': "h", 'ц': "c", 'ч': "ch", 'ш': "sh", 'щ': "sch",
	'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
}

// slugify превращает заголовок в латинский идентификатор раздела.
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(s) {
		if t, ok := translit[r]; ok {
			if t == "" {
				continue
			}
			b.WriteString(t)
			dash = false
			continue
		}
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// ghAnchor повторяет правило якоря GitHub для заголовка: нижний регистр,
// буквы и цифры сохраняются, пробелы становятся дефисом. По нему ссылки
// вида speech.md#серверный-голос-silero находят наш латинский слаг.
func ghAnchor(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(stripTags(s)) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_':
			b.WriteRune(r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}
