// Письма уведомлений: личные сообщения и новые поступления.
//
// Правила те же, что и у остальных писем: текстовый + HTML-вариант, язык
// получателя (ru/en), без маркетинга. В HTML всё экранируется.
package mail

import (
	"fmt"
	"html"
	"strings"
)

// DirectMessage собирает письмо о непрочитанных личных сообщениях.
// Ссылка ведёт на диалог; писем на каждую реплику не шлём — в письме
// количество непрочитанных и превью последнего сообщения.
func DirectMessage(lang, libraryName, userName, peerName, link string, count int, preview string) Letter {
	lang = Lang(lang)
	name := fallbackName(lang, userName)
	peer := fallbackName(lang, peerName)
	if count < 1 {
		count = 1
	}
	if lang == "ru" {
		subject := "Новое сообщение — " + libraryName
		text := fmt.Sprintf(`Здравствуйте, %s!

У вас новое личное сообщение от %s (%d непрочитанных) в библиотеке «%s».

«%s»

Открыть переписку:
%s

—
Вы получаете это письмо, потому что сообщение пришло, пока вы не были на сайте.
Отключить письма об этом диалоге можно на странице переписки.`,
			name, peer, count, libraryName, preview, link)
		htmlBody := fmt.Sprintf(`<p>Здравствуйте, %s!</p>
<p>У вас новое личное сообщение от <b>%s</b> (%d непрочитанных) в библиотеке «%s».</p>
<blockquote style="margin:12px 0;padding:8px 12px;border-left:3px solid #ccc;color:#555">%s</blockquote>
<p><a href="%s">Открыть переписку</a></p>
<hr><p style="color:#888;font-size:12px">Вы получаете это письмо, потому что сообщение пришло, пока вы не были на сайте.
Отключить письма об этом диалоге можно на странице переписки.</p>`,
			html.EscapeString(name), html.EscapeString(peer), count, html.EscapeString(libraryName),
			html.EscapeString(preview), html.EscapeString(link))
		return Letter{Subject: subject, Text: text, HTML: htmlBody}
	}

	subject := "New message — " + libraryName
	text := fmt.Sprintf(`Hello %s,

You have a new direct message from %s (%d unread) in the library "%s".

"%s"

Open the conversation:
%s

—
You receive this e-mail because the message arrived while you were away.
You can turn off e-mail for this conversation on the conversation page.`,
		name, peer, count, libraryName, preview, link)
	htmlBody := fmt.Sprintf(`<p>Hello %s,</p>
<p>You have a new direct message from <b>%s</b> (%d unread) in the library "%s".</p>
<blockquote style="margin:12px 0;padding:8px 12px;border-left:3px solid #ccc;color:#555">%s</blockquote>
<p><a href="%s">Open the conversation</a></p>
<hr><p style="color:#888;font-size:12px">You receive this e-mail because the message arrived while you were away.
You can turn off e-mail for this conversation on the conversation page.</p>`,
		html.EscapeString(name), html.EscapeString(peer), count, html.EscapeString(libraryName),
		html.EscapeString(preview), html.EscapeString(link))
	return Letter{Subject: subject, Text: text, HTML: htmlBody}
}

// NewBooks — строка сводки о новых поступлениях.
type NewBooks struct {
	Title   string
	Authors string
	URL     string
}

// NewBooksLetter собирает письмо-сводку о новых поступлениях библиотеки.
// books — список добавленных книг; link — адрес раздела «Новые поступления»;
// more — сколько ещё книг добавлено сверх показанных (0 — нет).
func NewBooksLetter(lang, libraryName, userName, link string, books []NewBooks, total, more int) Letter {
	lang = Lang(lang)
	name := fallbackName(lang, userName)
	if total < len(books) {
		total = len(books)
	}
	if lang == "ru" {
		subject := fmt.Sprintf("Новые поступления: %d — %s", total, libraryName)
		text := fmt.Sprintf("Здравствуйте, %s!\n\nВ библиотеке «%s» появились новые книги (%d):\n\n",
			name, libraryName, total)
		htmlBody := fmt.Sprintf("<p>Здравствуйте, %s!</p>\n<p>В библиотеке «%s» появились новые книги (%d):</p>\n<ul>\n",
			html.EscapeString(name), html.EscapeString(libraryName), total)
		for _, b := range books {
			title := b.Title
			if b.Authors != "" {
				title = b.Title + " — " + b.Authors
			}
			text += "• " + title + "\n"
			htmlBody += fmt.Sprintf(`<li><a href="%s">%s</a></li>`+"\n",
				html.EscapeString(b.URL), html.EscapeString(title))
		}
		if more > 0 {
			text += fmt.Sprintf("\n…и ещё %d.\n", more)
			htmlBody += fmt.Sprintf("<li>…и ещё %d.</li>\n", more)
		}
		text += "\nВсе новинки: " + link + "\n\n—\nВы получаете это письмо по подписке на новые поступления. " +
			"Отключить её можно в профиле.\n"
		htmlBody += fmt.Sprintf("</ul>\n<p><a href=\"%s\">Все новинки</a></p>\n"+
			"<hr><p style=\"color:#888;font-size:12px\">Вы получаете это письмо по подписке на новые поступления. "+
			"Отключить её можно в профиле.</p>", html.EscapeString(link))
		return Letter{Subject: subject, Text: text, HTML: htmlBody}
	}

	subject := fmt.Sprintf("New arrivals: %d — %s", total, libraryName)
	text := fmt.Sprintf("Hello %s,\n\nNew books have arrived at the library \"%s\" (%d):\n\n",
		name, libraryName, total)
	htmlBody := fmt.Sprintf("<p>Hello %s,</p>\n<p>New books have arrived at the library \"%s\" (%d):</p>\n<ul>\n",
		html.EscapeString(name), html.EscapeString(libraryName), total)
	for _, b := range books {
		title := b.Title
		if b.Authors != "" {
			title = b.Title + " — " + b.Authors
		}
		text += "• " + title + "\n"
		htmlBody += fmt.Sprintf(`<li><a href="%s">%s</a></li>`+"\n",
			html.EscapeString(b.URL), html.EscapeString(title))
	}
	if more > 0 {
		text += fmt.Sprintf("\n…and %d more.\n", more)
		htmlBody += fmt.Sprintf("<li>…and %d more.</li>\n", more)
	}
	text += "\nAll new arrivals: " + link + "\n\n—\nYou receive this e-mail because you subscribed to " +
		"new arrivals. You can turn it off in your profile.\n"
	htmlBody += fmt.Sprintf("</ul>\n<p><a href=\"%s\">All new arrivals</a></p>\n"+
		"<hr><p style=\"color:#888;font-size:12px\">You receive this e-mail because you subscribed to "+
		"new arrivals. You can turn it off in your profile.</p>", html.EscapeString(link))
	return Letter{Subject: subject, Text: text, HTML: htmlBody}
}

// fallbackName подставляет обращение по умолчанию для пустого имени.
func fallbackName(lang, name string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	if lang == "ru" {
		return "читатель"
	}
	return "reader"
}
