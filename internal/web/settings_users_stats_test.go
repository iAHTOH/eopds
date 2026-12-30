package web

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

func userSessionCookie(t *testing.T, st store.Store, id int64) *http.Cookie {
	t.Helper()
	sid, err := newSessionID()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateSession(context.Background(), sid, id, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: sid}
}

func TestUsersPageShowsStatsAfterResetPassword(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	readerID, err := st.CreateManagedUser(ctx, "stats-reader", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	modID, err := st.CreateManagedUser(ctx, "stats-mod", "", "hash", "moderator", false)
	if err != nil {
		t.Fatal(err)
	}

	_, admin, _ := adminSession(t, srv)
	page := doWithCookies(t, srv, http.MethodGet, "/settings?sec=users&lang=ru", nil, nil, admin)
	if page.Code != http.StatusOK {
		t.Fatalf("GET /settings?sec=users: %d", page.Code)
	}
	body := page.Body.String()
	statsURL := `data-stats-url="/settings/users/` + itoa64(readerID) + `/stats?lang=ru"`
	reset := `/settings/users/` + itoa64(readerID) + `/password`
	deleteURL := `/settings/users/` + itoa64(readerID) + `/delete`
	if !strings.Contains(body, statsURL) || !strings.Contains(body, `aria-controls="user-stats-`+itoa64(readerID)+`"`) ||
		!strings.Contains(body, `id="user-stats-`+itoa64(readerID)+`"`) || !strings.Contains(body, "Статистика") {
		t.Fatalf("на странице пользователей нет кнопки и панели статистики:\n%s", body)
	}
	ri, si, di := strings.Index(body, reset), strings.Index(body, statsURL), strings.Index(body, deleteURL)
	if ri < 0 || si < 0 || si < ri || (di >= 0 && si > di) {
		t.Fatalf("кнопка статистики должна идти после сброса пароля и до удаления: reset=%d stats=%d delete=%d", ri, si, di)
	}
	panel := regexpPanel(body, readerID)
	if panel == "" || !strings.Contains(panel, `hidden`) {
		t.Fatalf("панель статистики должна быть скрыта по умолчанию: %q", panel)
	}

	// Модератор тоже видит кнопку статистики у читателя.
	mod := userSessionCookie(t, st, modID)
	modPage := doWithCookies(t, srv, http.MethodGet, "/settings?sec=users&lang=ru", nil, nil, mod)
	if modPage.Code != http.StatusOK || !strings.Contains(modPage.Body.String(), statsURL) {
		t.Fatalf("модератор не видит кнопку статистики читателя (код %d)", modPage.Code)
	}
}

func regexpPanel(body string, id int64) string {
	// Небольшой помощник без regexp: вырезаем строку панели по id.
	marker := `id="user-stats-` + itoa64(id) + `"`
	i := strings.Index(body, marker)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(body[:i], "<tr")
	if start < 0 {
		start = i
	}
	end := strings.Index(body[i:], "</tr>")
	if end < 0 {
		return ""
	}
	return body[start : i+end]
}

func TestUserStatsEndpointShowsActivityJournal(t *testing.T) {
	srv, st := newTestServer(t)
	ctx := context.Background()
	readerID, err := st.CreateManagedUser(ctx, "activity-reader", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := st.GetUserByID(ctx, readerID)
	if err != nil {
		t.Fatal(err)
	}
	otherID, err := st.CreateManagedUser(ctx, "activity-other", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.GetUserByID(ctx, otherID)
	if err != nil {
		t.Fatal(err)
	}
	srv.logEventUser(ctx, reader, store.EventInfo, "book.download",
		map[string]string{"book": "Маугли", "_book_id": "42"})
	srv.logEventUser(ctx, reader, store.EventInfo, "book.rate",
		map[string]string{"book": "Маугли", "stars": "4.5", "_book_id": "42"})
	srv.logEventUser(ctx, other, store.EventInfo, "book.download",
		map[string]string{"book": "Чужая книга", "_book_id": "99"})

	_, admin, _ := adminSession(t, srv)
	target := "/settings/users/" + itoa64(readerID) + "/stats?lang=ru"
	w := doWithCookies(t, srv, http.MethodGet, target, nil, nil, admin)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d", target, w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Errorf("Content-Type = %q, ожидался HTML-фрагмент", ct)
	}
	body := w.Body.String()
	for _, want := range []string{
		"скачал книгу",
		"оценил книгу",
		"Маугли",
		"4.5 из 5",
		`href="/library/book/42"`,
		`class="events-list`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("в статистике пользователя нет %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "Чужая книга") {
		t.Error("в статистику попали события другого пользователя")
	}
	if strings.Contains(body, "activity-reader —") || strings.Contains(body, "роль") {
		t.Errorf("в персональной панели не нужно повторять имя и роль автора:\n%s", body)
	}

	// Пустая статистика — понятная заглушка.
	emptyID, err := st.CreateManagedUser(ctx, "activity-empty", "", "hash", "reader", false)
	if err != nil {
		t.Fatal(err)
	}
	w = doWithCookies(t, srv, http.MethodGet, "/settings/users/"+itoa64(emptyID)+"/stats?lang=ru", nil, nil, admin)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Пока нет событий активности") {
		t.Fatalf("пустая статистика: код %d, тело %q", w.Code, w.Body.String())
	}

	// Модератор может смотреть статистику читателя, но не админа/root.
	modID, err := st.CreateManagedUser(ctx, "activity-mod", "", "hash", "moderator", false)
	if err != nil {
		t.Fatal(err)
	}
	mod := userSessionCookie(t, st, modID)
	if w = doWithCookies(t, srv, http.MethodGet, target, nil, nil, mod); w.Code != http.StatusOK {
		t.Errorf("модератору закрыта статистика читателя: %d", w.Code)
	}
	root, err := st.ListUsers(ctx)
	if err != nil || len(root) == 0 {
		t.Fatalf("list users: %v", err)
	}
	var rootID int64
	for _, u := range root {
		if u.IsRoot {
			rootID = u.ID
			break
		}
	}
	if w = doWithCookies(t, srv, http.MethodGet, "/settings/users/"+itoa64(rootID)+"/stats", nil, nil, mod); w.Code != http.StatusForbidden {
		t.Errorf("модератор не должен видеть статистику root: код %d", w.Code)
	}

	// Читатель не имеет доступа к статистике.
	readerSess := userSessionCookie(t, st, readerID)
	if w = doWithCookies(t, srv, http.MethodGet, target, nil, nil, readerSess); w.Code != http.StatusForbidden {
		t.Errorf("читателю доступна статистика: код %d", w.Code)
	}
}
