package i18n

import "testing"

// Сверяем наборы ключей, чтобы интерфейс не показывал пользователю сырые ключи переводов.
func TestTranslationsInSync(t *testing.T) {
	b, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := b.table[DefaultLang]
	if len(base) == 0 {
		t.Fatalf("нет переводов для языка по умолчанию %q", DefaultLang)
	}
	for _, lang := range b.Languages() {
		cur := b.table[lang]
		for k := range base {
			if _, ok := cur[k]; !ok {
				t.Errorf("%s: нет перевода ключа %q", lang, k)
			}
		}
		for k := range cur {
			if _, ok := base[k]; !ok {
				t.Errorf("%s: лишний ключ %q (нет в %s)", lang, k, DefaultLang)
			}
			if cur[k] == "" {
				t.Errorf("%s: пустой перевод ключа %q", lang, k)
			}
		}
	}
}
