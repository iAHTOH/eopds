package help

import (
	"regexp"
	"strings"
	"testing"

	"github.com/iAHTOH/eopds/docs"
)

func TestLoadRealDocs(t *testing.T) {
	book, err := Load(docs.FS, "0.1.75")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	t.Logf("руководство %q: %d глав, %d групп", book.Title, len(book.Order), len(book.Groups))
	for _, g := range book.Groups {
		t.Logf("группа %q (%d):", g.Title, len(g.Pages))
		for _, p := range g.Pages {
			t.Logf("  %-28s %-34q %d разд., ~%d мин\n      %s", p.Slug, p.Title, len(p.Sections), p.Minutes, p.Summary)
		}
	}
	if len(book.Order) < 25 {
		t.Fatalf("глав мало: %d", len(book.Order))
	}
	if len(book.Groups) < 3 {
		t.Fatalf("групп мало: %d", len(book.Groups))
	}
	for i, p := range book.Order {
		if p.Title == "" {
			t.Errorf("%s: нет заголовка", p.Slug)
		}
		if p.Summary == "" {
			t.Errorf("%s: нет аннотации (первого абзаца)", p.Slug)
		}
		if len(p.Body) == 0 {
			t.Errorf("%s: пустое тело", p.Slug)
		}
		if p.Order != i+1 {
			t.Errorf("%s: порядок %d, ожидался %d", p.Slug, p.Order, i+1)
		}
		if i > 0 && p.Prev != book.Order[i-1] {
			t.Errorf("%s: неверная предыдущая глава", p.Slug)
		}
		if i+1 < len(book.Order) && p.Next != book.Order[i+1] {
			t.Errorf("%s: неверная следующая глава", p.Slug)
		}
	}
}

func TestLinksRewritten(t *testing.T) {
	book, err := Load(docs.FS, "test")
	if err != nil {
		t.Fatal(err)
	}
	hrefRe := regexp.MustCompile(`href="([^"]+)"`)
	srcRe := regexp.MustCompile(`src="([^"]+)"`)
	for _, p := range book.Order {
		body := string(p.Body)
		for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
			h := m[1]
			ok := strings.HasPrefix(h, "/") || strings.HasPrefix(h, "http") ||
				strings.HasPrefix(h, "#") || strings.HasPrefix(h, "mailto:")
			if !ok {
				t.Errorf("%s: относительная ссылка осталась: %s", p.Slug, h)
			}
			if strings.HasPrefix(h, "/help/") && strings.Contains(h, ".md") {
				t.Errorf("%s: ссылка на markdown вместо главы: %s", p.Slug, h)
			}
		}
		for _, m := range srcRe.FindAllStringSubmatch(body, -1) {
			if !strings.HasPrefix(m[1], "/help/") && !strings.HasPrefix(m[1], "http") {
				t.Errorf("%s: картинка не переписана: %s", p.Slug, m[1])
			}
		}
	}
	// Ссылка на главу ведёт на /help, а не на файл.
	var sawHelp bool
	for _, p := range book.Order {
		if strings.Contains(string(p.Body), `href="/help/`) {
			sawHelp = true
			break
		}
	}
	if !sawHelp {
		t.Error("ни одной ссылки /help/ не найдено")
	}
}

func TestAnchorsLatin(t *testing.T) {
	book, err := Load(docs.FS, "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range book.Order {
		for _, s := range p.Sections {
			if s.ID == "" {
				t.Errorf("%s: раздел %q без id", p.Slug, s.Title)
			}
			for _, r := range s.ID {
				if r > 127 {
					t.Errorf("%s: id раздела %q не латиницей", p.Slug, s.ID)
				}
			}
		}
	}
}

// Явные якоря из документов: одиночный <a id="..."></a> остаётся в теле
// главы без обёртки <p>, иначе он становится аннотацией и даёт пустой отступ.
func TestExplicitAnchors(t *testing.T) {
	book, err := Load(docs.FS, "test")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"admin/backup":           {"settings-backup", "schedule", "restore"},
		"admin/i18n-themes":      {"settings-general"},
		"admin/scanner":          {"settings-scan", "schedule"},
		"admin/self-update":      {"settings-updates"},
		"admin/logging":          {"settings-log"},
		"admin/users":            {"settings-users"},
		"guide/library":          {"settings-genres"},
		"guide/mail":             {"settings-mail"},
		"guide/telegram":         {"settings-telegram"},
		"guide/whatsapp":         {"settings-whatsapp"},
		"guide/speech":           {"settings-speech"},
		"guide/profile-settings": {"settings-profile"},
	}
	for slug, anchors := range want {
		page, ok := book.Pages[slug]
		if !ok {
			t.Errorf("нет главы %s", slug)
			continue
		}
		for _, a := range anchors {
			if !strings.Contains(string(page.Body), `<a id="`+a+`"></a>`) {
				t.Errorf("%s: нет якоря %s", slug, a)
			}
		}
	}
	for _, p := range book.Order {
		body := string(p.Body)
		if strings.Contains(body, `<p><a id=`) {
			t.Errorf("%s: якорь завёрнут в абзац", p.Slug)
		}
		if strings.HasPrefix(body, "<a id=") && p.Summary == "" {
			t.Errorf("%s: аннотация потеряна", p.Slug)
		}
	}
}
