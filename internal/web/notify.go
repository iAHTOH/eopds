package web

// Фоновые уведомления: личные сообщения и новые поступления.
//
// Работают из цикла обслуживания (maintenanceLoop, раз в maintInterval):
//   - ЛС: очередь dm_notifications заполняется при отправке сообщения
//     (DMSend → DMAddNotification с задержкой dmNotifyDelay). Письмо уходит
//     один раз на диалог и только если получатель всё ещё не прочитал
//     сообщения (проверка выполняется в DMDueNotifications);
//   - новинки: для подписчиков (user_subscriptions, kind=new_books)
//     собирается сводка о книгах, добавленных с прошлого прохода. Момент
//     прошлого прохода хранится в settings (subscriptions.new_books_last_ts).
//     Интервал между сводками — настройка subscriptions.new_books_interval_hours.
//
// Если очередь пуста или почта не настроена, работа не выполняется.

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

// Ключи настроек и константы сводки о новинках.
const (
	newBooksLastTSKey     = "subscriptions.new_books_last_ts"
	newBooksIntervalKey   = "subscriptions.new_books_interval_hours"
	newBooksPeriodKey     = "subscriptions.new_books_period_days"
	newBooksDefaultHours  = 24
	newBooksDefaultPeriod = 1
	// newBooksShown — сколько книг перечисляем в письме (остальные — «и ещё N»).
	newBooksShown = 10
)

// subscriptionsRun доставляет уведомления по почте и в Telegram.
// Возвращает число отправленных уведомлений (для тестов и лога).
func (s *Server) subscriptionsRun(ctx context.Context, st store.Store) int {
	if st == nil {
		return 0
	}
	n := s.sendDMNotifications(ctx, st)
	n += s.sendNewBooksDigest(ctx, st)
	n += s.sendTelegramNotifications(ctx, st)
	n += s.sendWhatsAppNotifications(ctx, st)
	return n
}

// settingInt читает целочисленную настройку (def — если нет/некорректна).
func settingInt(ctx context.Context, st store.Store, key string, def int) int {
	raw, err := st.GetSetting(ctx, key)
	if err != nil || strings.TrimSpace(raw) == "" {
		return def
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return def
	}
	return v
}

// sendDMNotifications отправляет накопившиеся письма о непрочитанных ЛС.
// Возвращает число писем, поставленных в отправку.
func (s *Server) sendDMNotifications(ctx context.Context, st store.Store) int {
	if st == nil {
		return 0
	}
	settings, err := st.GetMailSettings(ctx)
	if err != nil || !settings.Enabled || !toMailSettings(settings).Configured() {
		return 0
	}
	items, err := st.DMDueNotifications(ctx, 50)
	if err != nil {
		s.log.Warn("notify: dm queue", "err", err)
		return 0
	}
	sent := 0
	for _, it := range items {
		// Нет адреса или читать уже нечего — закрываем запись, чтобы она не
		// висела в очереди (повторная отправка не нужна).
		if strings.TrimSpace(it.Email) == "" || it.Count == 0 {
			if err := st.DMMarkNotificationSent(ctx, it.ID, ""); err != nil {
				s.log.Warn("notify: dm close", "err", err)
			}
			continue
		}
		lang := mail.Lang(it.Lang)
		link := strings.TrimRight(s.publicBaseURL(ctx, st), "/") + "/messages/" +
			strconv.FormatInt(it.ConversationID, 10)
		letter := mail.DirectMessage(lang, "EOPDS", it.UserName, it.PeerName, link,
			int(it.Count), it.Preview)
		s.mail.sendAsync(toMailSettings(settings), mail.Message{
			To:       it.Email,
			ToName:   it.UserName,
			Subject:  letter.Subject,
			Text:     letter.Text,
			HTML:     letter.HTML,
			Template: mail.TemplateDirectMessage,
			Lang:     lang,
			UserID:   it.UserID,
		})
		if err := st.DMMarkNotificationSent(ctx, it.ID, ""); err != nil {
			s.log.Warn("notify: dm mark", "err", err)
		}
		sent++
	}
	if sent > 0 {
		s.logEvent(ctx, store.EventInfo, "dm.notified", map[string]string{
			"count": strconv.Itoa(sent),
		})
	}
	return sent
}

// sendNewBooksDigest рассылает сводку о новых поступлениях подписчикам.
// Обновляет отметку последнего прохода только если рассылка выполнена
// (или подписчиков нет) — чтобы книги не потерялись при ошибке.
func (s *Server) sendNewBooksDigest(ctx context.Context, st store.Store) int {
	if st == nil {
		return 0
	}
	// Интервал: настройка в часах (по умолчанию — сутки). Считаем по отметке
	// прошлого прохода, а не по тику обслуживания — так сводка не зависит от
	// сдвигов расписания.
	intervalH := settingInt(ctx, st, newBooksIntervalKey, newBooksDefaultHours)
	periodD := settingInt(ctx, st, newBooksPeriodKey, newBooksDefaultPeriod)
	now := time.Now().UTC()
	nowMS := now.UnixMilli()

	var lastMS int64
	if raw, err := st.GetSetting(ctx, newBooksLastTSKey); err == nil {
		if v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64); err == nil {
			lastMS = v
		}
	}
	if lastMS == 0 {
		// Первый запуск: запоминаем точку отсчёта, писем не шлём (иначе
		// подписчик получил бы сводку обо всей библиотеке).
		_ = st.SetSetting(ctx, newBooksLastTSKey, strconv.FormatInt(nowMS, 10), 0)
		return 0
	}
	if nowMS-lastMS < int64(time.Duration(intervalH)*time.Hour/time.Millisecond) {
		return 0
	}

	recipients, err := st.SubscriptionRecipients(ctx, store.SubscriptionNewBooks)
	if err != nil {
		s.log.Warn("notify: new books recipients", "err", err)
		return 0
	}
	if len(recipients) == 0 {
		_ = st.SetSetting(ctx, newBooksLastTSKey, strconv.FormatInt(nowMS, 10), 0)
		return 0
	}
	settings, err := st.GetMailSettings(ctx)
	if err != nil || !settings.Enabled || !toMailSettings(settings).Configured() {
		// Почта недоступна — отметку не двигаем: сводка уйдёт после настройки.
		return 0
	}
	// Окно: не больше periodD дней назад (даже если рассылка долго не шла),
	// иначе письмо разрослось бы.
	fromMS := lastMS
	if min := now.AddDate(0, 0, -periodD).UnixMilli(); min > fromMS {
		fromMS = min
	}
	books, err := st.BooksAddedSince(ctx, fromMS, newBooksShown+1)
	if err != nil {
		s.log.Warn("notify: new books", "err", err)
		return 0
	}
	if len(books) == 0 {
		_ = st.SetSetting(ctx, newBooksLastTSKey, strconv.FormatInt(nowMS, 10), 0)
		return 0
	}
	more := 0
	if len(books) > newBooksShown {
		more = len(books) - newBooksShown
		books = books[:newBooksShown]
	}
	base := strings.TrimRight(s.publicBaseURL(ctx, st), "/")
	listURL := base + "/library/new"
	lines := make([]mail.NewBooks, 0, len(books))
	for _, b := range books {
		authors := make([]string, 0, len(b.Authors))
		for _, a := range b.Authors {
			authors = append(authors, a.Name)
		}
		lines = append(lines, mail.NewBooks{
			Title:   b.Title,
			Authors: strings.Join(authors, ", "),
			URL:     base + "/library/book/" + strconv.FormatInt(b.ID, 10),
		})
	}
	// Сколько книг упомянуто в письме: показанные + «ещё N».
	total := len(books) + more
	sent := 0
	for _, rc := range recipients {
		lang := mail.Lang(rc.Lang)
		letter := mail.NewBooksLetter(lang, "EOPDS", rc.Name, listURL, lines, total, more)
		s.mail.sendAsync(toMailSettings(settings), mail.Message{
			To:       rc.Email,
			ToName:   rc.Name,
			Subject:  letter.Subject,
			Text:     letter.Text,
			HTML:     letter.HTML,
			Template: mail.TemplateNewBooks,
			Lang:     lang,
			UserID:   rc.UserID,
		})
		sent++
	}
	_ = st.SetSetting(ctx, newBooksLastTSKey, strconv.FormatInt(nowMS, 10), 0)
	if sent > 0 {
		s.logEvent(ctx, store.EventInfo, "subscriptions.new_books_sent", map[string]string{
			"count": strconv.Itoa(sent),
			"books": strconv.Itoa(total),
		})
	}
	return sent
}

// publicBaseURL — абсолютный базовый адрес портала без запроса (для фоновых
// задач): сначала настройка «публичный адрес», иначе локальный адрес сервера.
func (s *Server) publicBaseURL(ctx context.Context, st store.Store) string {
	if v := s.configuredBaseURL(ctx, st); v != "" {
		return v
	}
	if s.cfg.Addr != "" {
		addr := s.cfg.Addr
		if strings.HasPrefix(addr, ":") {
			addr = "localhost" + addr
		}
		return "http://" + addr
	}
	return "http://localhost:8080"
}
