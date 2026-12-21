package web

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/iAHTOH/eopds/internal/store"
)

func chatCommand(text string) (string, string) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return "", text
	}
	fields := strings.Fields(text)
	command, _, _ := strings.Cut(strings.ToLower(fields[0]), "@")
	return command, strings.Join(fields[1:], " ")
}

func chatSearchField(command string) string {
	switch command {
	case "", "/search":
		return "title"
	case "/author":
		return "author"
	case "/series":
		return "series"
	default:
		return ""
	}
}

func chatBookLabel(book store.LibraryBook) string {
	title := bookTitle(book)
	if len(book.Authors) != 0 {
		title += " — " + book.Authors[0].Name
	}
	if book.Format != "" && !strings.EqualFold(book.Format, "fb2") {
		title += " [" + strings.ToUpper(book.Format) + "]"
	}
	return title
}

type chatBookDelivery struct {
	channel     string
	message     func(context.Context, string) error
	document    func(context.Context, string, string, io.Reader, int64) error
	tooLarge    error
	oversizeKey string
}

func (s *Server) sendChatBook(ctx context.Context, st store.Store, user *store.User, id int64, tr func(string) string, delivery chatBookDelivery) error {
	book, err := st.GetBook(ctx, id)
	if err != nil {
		return delivery.message(ctx, tr("telegram.file_unavailable"))
	}
	if !mayDownloadBook(user, book) {
		return delivery.message(ctx, tr("lib.restricted_denied"))
	}
	src, err := st.BookFile(ctx, id)
	if err != nil {
		return delivery.message(ctx, tr("telegram.file_unavailable"))
	}
	defer src.Reader.Close()
	fileName := trimText(bookTitle(book), 120) + "." + book.Format
	if !strings.EqualFold(book.Format, "fb2") && src.Filename != "" {
		fileName = filepath.Base(src.Filename)
	}
	name := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return '_'
		}
		return r
	}, fileName)
	if err := delivery.document(ctx, name, src.ContentType, src.Reader, src.Size); err != nil {
		if errors.Is(err, delivery.tooLarge) {
			text := tr(delivery.oversizeKey)
			if base := s.configuredBaseURL(ctx, st); base != "" {
				text += "\n" + base + "/library/book/" + strconv.FormatInt(id, 10)
			}
			return delivery.message(ctx, text)
		}
		s.log.Warn("chat: send book", "channel", delivery.channel, "book", id, "err", err)
		return delivery.message(ctx, tr("telegram.file_unavailable"))
	}
	if err := st.AddToShelf(ctx, user.ID, id); err != nil {
		s.log.Warn("chat: add to shelf", "channel", delivery.channel, "book", id, "err", err)
	}
	s.recordDownload(context.WithValue(ctx, userCtxKey, user), book, book.Format)
	return nil
}
