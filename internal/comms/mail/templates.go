// Письма EOPDS: тема и текст (текстовая + HTML-часть) на языке получателя.
//
// Тексты простые и нейтральные: библиотека к поставщику почты отношения не
// имеет, поэтому без маркетинга и «страшных» формулировок. Язык выбирается по
// предпочтению пользователя (ru/en), по умолчанию — английский.
package mail

import (
	"fmt"
	"html"
	"strings"
)

// Lang выбирает поддерживаемый язык письма (ru/en), иначе "en".
func Lang(pref string) string {
	if strings.HasPrefix(strings.ToLower(pref), "ru") {
		return "ru"
	}
	return "en"
}

// Letter — готовое к отправке письмо (тема + части).
type Letter struct {
	Subject string
	Text    string
	HTML    string
}

// PasswordReset собирает письмо со ссылкой сброса пароля.
// link — полный URL вида https://host/reset?token=...; ttl — срок жизни.
func PasswordReset(lang, libraryName, userName, link, ttl string) Letter {
	lang = Lang(lang)
	name := strings.TrimSpace(userName)
	if name == "" {
		if lang == "ru" {
			name = "читатель"
		} else {
			name = "reader"
		}
	}
	if lang == "ru" {
		subject := "Сброс пароля — " + libraryName
		text := fmt.Sprintf(`Здравствуйте, %s!

Вы запросили сброс пароля в библиотеке «%s».

Перейдите по ссылке, чтобы задать новый пароль:
%s

Ссылка действует %s и может быть использована один раз.

Если вы не запрашивали сброс пароля, просто проигнорируйте это письмо —
пароль останется прежним.

—
Это письмо отправлено автоматически, отвечать на него не нужно.`,
			name, libraryName, link, ttl)
		htmlBody := fmt.Sprintf(`<p>Здравствуйте, %s!</p>
<p>Вы запросили сброс пароля в библиотеке «%s».</p>
<p><a href="%s">Задать новый пароль</a></p>
<p>Ссылка действует %s и может быть использована один раз.</p>
<p>Если вы не запрашивали сброс пароля, просто проигнорируйте это письмо — пароль останется прежним.</p>
<hr><p style="color:#888;font-size:12px">Это письмо отправлено автоматически, отвечать на него не нужно.</p>`,
			html.EscapeString(name), html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl))
		return Letter{Subject: subject, Text: text, HTML: htmlBody}
	}

	subject := "Password reset — " + libraryName
	text := fmt.Sprintf(`Hello %s,

You requested a password reset for the library "%s".

Follow the link below to set a new password:
%s

The link is valid for %s and can be used once.

If you did not request a password reset, just ignore this message —
your password will stay unchanged.

—
This message was sent automatically; please do not reply.`,
		name, libraryName, link, ttl)
	htmlBody := fmt.Sprintf(`<p>Hello %s,</p>
<p>You requested a password reset for the library "%s".</p>
<p><a href="%s">Set a new password</a></p>
<p>The link is valid for %s and can be used once.</p>
<p>If you did not request a password reset, just ignore this message — your password will stay unchanged.</p>
<hr><p style="color:#888;font-size:12px">This message was sent automatically; please do not reply.</p>`,
		html.EscapeString(name), html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl))
	return Letter{Subject: subject, Text: text, HTML: htmlBody}
}

// VerifyEmail собирает письмо со ссылкой подтверждения адреса и (по желанию)
// шестизначным кодом.
// link — полный URL вида https://host/verify?token=...; ttl — срок жизни;
// code — 6-значный код для ввода в профиле (пустая строка — не выводится).
//
// Код передаётся вариадическим аргументом: старые вызовы без кода
// продолжают работать, новый сценарий передаёт код явно.
func VerifyEmail(lang, libraryName, userName, link, ttl string, code ...string) Letter {
	lang = Lang(lang)
	name := strings.TrimSpace(userName)
	if name == "" {
		if lang == "ru" {
			name = "читатель"
		} else {
			name = "reader"
		}
	}
	codeStr := ""
	if len(code) > 0 {
		codeStr = strings.TrimSpace(code[0])
	}
	// Блок «или введите код» выводим только если код задан.
	codeTextRU, codeHTMLRU := "", ""
	codeTextEN, codeHTMLEN := "", ""
	if codeStr != "" {
		codeTextRU = "\n\nИли введите код в профиле (Настройки → Профиль → «Код из письма»):\n  " + codeStr
		codeHTMLRU = "<p>Или введите код в профиле (Настройки → Профиль → «Код из письма»):</p>\n" +
			"<p style=\"font-size:24px;font-weight:700;letter-spacing:6px;font-family:monospace\">" +
			html.EscapeString(codeStr) + "</p>"
		codeTextEN = "\n\nOr enter the code in your profile (Settings → Profile → \"Code from the email\"):\n  " + codeStr
		codeHTMLEN = "<p>Or enter the code in your profile (Settings → Profile → \"Code from the email\"):</p>\n" +
			"<p style=\"font-size:24px;font-weight:700;letter-spacing:6px;font-family:monospace\">" +
			html.EscapeString(codeStr) + "</p>"
	}

	if lang == "ru" {
		subject := "Подтверждение адреса — " + libraryName
		text := fmt.Sprintf(`Здравствуйте, %s!

Вы указали этот адрес в библиотеке «%s» или администратор выдал на него
доступ. Чтобы подтвердить адрес, перейдите по ссылке:
%s

Ссылка действует %s и может быть использована один раз.%s

Если вы ничего не указывали, просто проигнорируйте это письмо —
адрес останется неподтверждённым, а доступ — без изменений.

—
Это письмо отправлено автоматически, отвечать на него не нужно.`,
			name, libraryName, link, ttl, codeTextRU)
		htmlBody := fmt.Sprintf(`<p>Здравствуйте, %s!</p>
<p>Вы указали этот адрес в библиотеке «%s» или администратор выдал на него доступ.</p>
<p><a href="%s">Подтвердить адрес</a></p>
<p>Ссылка действует %s и может быть использована один раз.</p>
%s
<p>Если вы ничего не указывали, просто проигнорируйте это письмо — адрес останется неподтверждённым, а доступ — без изменений.</p>
<hr><p style="color:#888;font-size:12px">Это письмо отправлено автоматически, отвечать на него не нужно.</p>`,
			html.EscapeString(name), html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl), codeHTMLRU)
		return Letter{Subject: subject, Text: text, HTML: htmlBody}
	}

	subject := "Confirm your e-mail — " + libraryName
	text := fmt.Sprintf(`Hello %s,

This address was added to the library "%s" or an administrator granted access to it.
To confirm the address, follow the link below:
%s

The link is valid for %s and can be used once.%s

If this was not you, just ignore this message — the address will stay
unconfirmed and your access will not change.

—
This message was sent automatically; please do not reply.`,
		name, libraryName, link, ttl, codeTextEN)
	htmlBody := fmt.Sprintf(`<p>Hello %s,</p>
<p>This address was added to the library "%s" or an administrator granted access to it.</p>
<p><a href="%s">Confirm the address</a></p>
<p>The link is valid for %s and can be used once.</p>
%s
<p>If this was not you, just ignore this message — the address will stay unconfirmed and your access will not change.</p>
<hr><p style="color:#888;font-size:12px">This message was sent automatically; please do not reply.</p>`,
		html.EscapeString(name), html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl), codeHTMLEN)
	return Letter{Subject: subject, Text: text, HTML: htmlBody}
}

// Test собирает тестовое письмо для проверки настроек.
// detail — сводка проверенного соединения (сервер, режим).
func Test(lang, libraryName, detail string) Letter {
	lang = Lang(lang)
	if lang == "ru" {
		return Letter{
			Subject: "Тестовое письмо — " + libraryName,
			Text: fmt.Sprintf(`Это тестовое письмо из библиотеки «%s».

Если вы его получили, отправка почты настроена правильно.

%s

—
Это письмо отправлено автоматически, отвечать на него не нужно.`,
				libraryName, detail),
			HTML: fmt.Sprintf(`<p>Это тестовое письмо из библиотеки «%s».</p>
<p>Если вы его получили, отправка почты настроена правильно.</p>
<p style="color:#888;font-size:12px">%s</p>`,
				html.EscapeString(libraryName), html.EscapeString(detail)),
		}
	}
	return Letter{
		Subject: "Test message — " + libraryName,
		Text: fmt.Sprintf(`This is a test message from the library "%s".

If you received it, outgoing mail is configured correctly.

%s

—
This message was sent automatically; please do not reply.`,
			libraryName, detail),
		HTML: fmt.Sprintf(`<p>This is a test message from the library "%s".</p>
<p>If you received it, outgoing mail is configured correctly.</p>
<p style="color:#888;font-size:12px">%s</p>`,
			html.EscapeString(libraryName), html.EscapeString(detail)),
	}
}

// Invite собирает письмо-приглашение в библиотеку.
// link — полный URL вида https://host/invite?token=...; ttl — срок жизни
// ссылки. По ссылке получатель сам задаёт логин и пароль.
func Invite(lang, libraryName, link, ttl string) Letter {
	lang = Lang(lang)
	if lang == "ru" {
		subject := "Приглашение в библиотеку — " + libraryName
		text := fmt.Sprintf(`Здравствуйте!

Вас пригласили в библиотеку «%s».

Чтобы создать учётную запись, перейдите по ссылке и задайте себе логин и
пароль:
%s

Ссылка действует %s и может быть использована один раз.

Если вы не ожидали приглашения, просто проигнорируйте это письмо.

—
Это письмо отправлено автоматически, отвечать на него не нужно.`,
			libraryName, link, ttl)
		htmlBody := fmt.Sprintf(`<p>Здравствуйте!</p>
<p>Вас пригласили в библиотеку «%s».</p>
<p><a href="%s">Создать учётную запись</a></p>
<p>По ссылке вы зададите себе логин и пароль. Ссылка действует %s и может быть использована один раз.</p>
<p>Если вы не ожидали приглашения, просто проигнорируйте это письмо.</p>
<hr><p style="color:#888;font-size:12px">Это письмо отправлено автоматически, отвечать на него не нужно.</p>`,
			html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl))
		return Letter{Subject: subject, Text: text, HTML: htmlBody}
	}

	subject := "Invitation to the library — " + libraryName
	text := fmt.Sprintf(`Hello,

You have been invited to the library "%s".

To create an account, follow the link and choose your login and password:
%s

The link is valid for %s and can be used once.

If you did not expect this invitation, just ignore this message.

—
This message was sent automatically; please do not reply.`,
		libraryName, link, ttl)
	htmlBody := fmt.Sprintf(`<p>Hello,</p>
<p>You have been invited to the library "%s".</p>
<p><a href="%s">Create an account</a></p>
<p>You will choose your login and password. The link is valid for %s and can be used once.</p>
<p>If you did not expect this invitation, just ignore this message.</p>
<hr><p style="color:#888;font-size:12px">This message was sent automatically; please do not reply.</p>`,
		html.EscapeString(libraryName), html.EscapeString(link), html.EscapeString(ttl))
	return Letter{Subject: subject, Text: text, HTML: htmlBody}
}

// EmailConfirmed welcomes the reader and shows how to connect to OPDS.
func EmailConfirmed(lang, name, username, opdsURL, profileURL string) Letter {
	nameHTML := html.EscapeString(name)
	usernameHTML := html.EscapeString(username)
	opdsHTML := html.EscapeString(opdsURL)
	profileHTML := html.EscapeString(profileURL)
	if Lang(lang) == "ru" {
		return Letter{
			Subject: "Адрес подтверждён — добро пожаловать в EOPDS",
			Text: fmt.Sprintf(`Здравствуйте, %s!

Ваш адрес подтверждён. Добро пожаловать в библиотеку EOPDS!

Чтобы получать книги в читалке, добавьте сетевой каталог OPDS.
Адрес каталога: %s
Логин: %s
Используйте пароль от своего аккаунта EOPDS.

Инструкция и выбор формата книг доступны в профиле:
%s`, name, opdsURL, username, profileURL),
			HTML: fmt.Sprintf(`<p>Здравствуйте, %s!</p>
<p>Ваш адрес подтверждён. Добро пожаловать в библиотеку EOPDS!</p>
<p>Чтобы получать книги в читалке, добавьте сетевой каталог OPDS.</p>
<p>Адрес каталога: <a href="%s">%s</a><br>Логин: <strong>%s</strong><br>
Используйте пароль от своего аккаунта EOPDS.</p>
<p><a href="%s">Инструкция и выбор формата книг в профиле</a></p>`,
				nameHTML, opdsHTML, opdsHTML, usernameHTML, profileHTML),
		}
	}
	return Letter{
		Subject: "Email confirmed — welcome to EOPDS",
		Text: fmt.Sprintf(`Hello %s,

Your email address is confirmed. Welcome to EOPDS!

To get books in your reading app, add an OPDS catalogue.
Catalogue URL: %s
Username: %s
Use your EOPDS account password.

See your profile for setup instructions and download formats:
%s`, name, opdsURL, username, profileURL),
		HTML: fmt.Sprintf(`<p>Hello %s,</p>
<p>Your email address is confirmed. Welcome to EOPDS!</p>
<p>To get books in your reading app, add an OPDS catalogue.</p>
<p>Catalogue URL: <a href="%s">%s</a><br>Username: <strong>%s</strong><br>
Use your EOPDS account password.</p>
<p><a href="%s">Setup instructions and download formats in your profile</a></p>`,
			nameHTML, opdsHTML, opdsHTML, usernameHTML, profileHTML),
	}
}
