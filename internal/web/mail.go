package web

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/iAHTOH/eopds/internal/comms/mail"
	"github.com/iAHTOH/eopds/internal/store"
)

// mailService отправляет письма в горутинах и фиксирует результат в БД.
// Записи queued после перезапуска остаются в журнале без повторной отправки.
type mailService struct {
	srv *Server
	mu  sync.RWMutex
	snd mail.Sender
	// timeout — предельное время одной отправки.
	timeout time.Duration
	// limiters — лениво создаваемые лимитеры по ключам (см. limiterFor).
	limiters map[string]*rateLimiter
}

// newMailService создаёт сервис отправки с реальным SMTP-клиентом.
func newMailService(srv *Server) *mailService {
	return &mailService{srv: srv, snd: mail.NewClient(), timeout: 30 * time.Second}
}

func (m *mailService) setSender(s mail.Sender) {
	m.mu.Lock()
	m.snd = s
	m.mu.Unlock()
}

func (m *mailService) sender() mail.Sender {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.snd
}

func toMailSettings(s store.MailSettings) mail.Settings {
	return mail.Settings{
		Enabled:    s.Enabled,
		Host:       s.Host,
		Port:       s.Port,
		Security:   s.Security,
		Username:   s.Username,
		Password:   s.Password,
		FromAddr:   s.FromAddr,
		FromName:   s.FromName,
		ReplyTo:    s.ReplyTo,
		VerifiedAt: s.VerifiedAt,
		VerifyMsg:  s.VerifyMsg,
	}
}

// limiterFor возвращает лимитер для указанного ключа, создавая его при первом
// обращении. Используется для сценариев, где лимитер заводится на получателя
// или на IP (подтверждение адреса: «не более N попыток на X»).
// Ленивое создание упрощает разбор сервера: новый лимитер не требует правок
// конструктора и тестовых хелперов.
func (m *mailService) limiterFor(key string, limit int, window time.Duration) *rateLimiter {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.limiters == nil {
		m.limiters = make(map[string]*rateLimiter)
	}
	l, ok := m.limiters[key]
	if !ok {
		l = newRateLimiter(limit, window)
		m.limiters[key] = l
	}
	return l
}

// sendAsync отправляет письмо в фоне и пишет журнал.
// Возвращает id записи журнала (0 — журнал недоступен).
func (m *mailService) sendAsync(settings mail.Settings, msg mail.Message) int64 {
	st := m.srv.getStore()
	if st == nil || m.srv.backgroundClosing() {
		return 0
	}
	journalCtx, cancel := context.WithTimeout(context.WithoutCancel(m.srv.appContext()), 5*time.Second)
	id, err := st.AddMailSent(journalCtx, store.MailSent{
		Recipient: msg.To,
		Subject:   msg.Subject,
		Template:  msg.Template,
		Status:    mail.StatusQueued,
		Lang:      msg.Lang,
		UserID:    msg.UserID,
	})
	cancel()
	if err != nil {
		m.srv.log.Warn("mail: journal", "err", err)
	}
	if !m.srv.GoBackground(func() { m.deliver(id, settings, msg) }) {
		return 0
	}
	return id
}

// deliver выполняет отправку и обновляет запись журнала.
func (m *mailService) deliver(id int64, settings mail.Settings, msg mail.Message) {
	// Отправка отменяется общим контекстом приложения при остановке.
	ctx, cancel := context.WithTimeout(m.srv.appContext(), m.timeout)
	defer cancel()

	res := m.sender().Send(ctx, settings, msg)
	status, errText := mail.StatusSent, ""
	if res.Err != nil {
		status, errText = mail.StatusError, res.Err.Error()
		m.srv.log.Warn("mail: send failed", "to", maskEmail(msg.To), "template", msg.Template, "err", res.Err)
	} else {
		m.srv.log.Info("mail: sent", "to", maskEmail(msg.To), "template", msg.Template)
	}

	// Журнал обновляем отдельным контекстом: отправка могла занять весь
	// таймаут или быть отменена при остановке, а запись должна успеть
	// сохраниться, пока БД ещё открыта.
	journalCtx, journalCancel := context.WithTimeout(context.WithoutCancel(m.srv.appContext()), 5*time.Second)
	defer journalCancel()
	st := m.srv.getStore()
	if st == nil || id <= 0 {
		return
	}
	if err := st.UpdateMailSent(journalCtx, id, status, errText, res.MessageID); err != nil {
		m.srv.log.Warn("mail: journal update", "err", err)
	}

	// Операционное событие: успех — info, ошибка — warn (категория mail.sent).
	args := map[string]string{"to": maskEmail(msg.To), "template": msg.Template}
	if res.Err != nil {
		args["error"] = trimText(res.Err.Error(), 200)
		m.srv.logEvent(journalCtx, store.EventWarn, "mail.error", args)
		return
	}
	m.srv.logEvent(journalCtx, store.EventInfo, "mail.sent", args)
}

// maskEmail скрывает локальную часть адреса для логов: "iv***@mail.ru".
func maskEmail(addr string) string {
	at := strings.LastIndexByte(addr, '@')
	if at <= 0 {
		return "***"
	}
	local := addr[:at]
	if len(local) > 2 {
		local = local[:2]
	}
	return local + "***" + addr[at:]
}
