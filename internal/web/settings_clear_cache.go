package web

// «Очистить кеш»: сброс производных метаданных книг (обложки, аннотации,
// переводчик) без перескана библиотеки.
//
// Зачем отдельная кнопка: после замены файлов на диске в БД остаются старые
// значения, а полный перескан 700k+ книг занимает часы. Сброс выполняется
// синхронно порциями по 10k строк: это секунды-минуты, а не часы, но всё
// равно может быть долгим на большой таблице — поэтому с ограничением по
// времени HTTP-клиента и понятным результатом в плашке.

import (
	"net/http"
	"strconv"
)

// queryInt64 читает int64 из query-параметра (0 при отсутствии/ошибке).
// Значение приходит из нашего же редиректа, поэтому недоверенный ввод
// не опасен: при мусоре просто покажем 0.
func queryInt64(r *http.Request, key string) int64 {
	n, err := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// handleClearCache сбрасывает кеш обложек, аннотаций и переводчика.
func (s *Server) handleClearCache(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	back := "/settings?sec=scan&lang=" + resolveLang(r) + "#cache"
	if r.PostFormValue("confirm") != "yes" {
		http.Redirect(w, r, back, http.StatusSeeOther)
		return
	}
	st := s.getStore()
	if st == nil {
		http.Redirect(w, r, back+"&cache_err=no_db", http.StatusSeeOther)
		return
	}

	// Очистка библиотеки и сброс кеша одновременно бессмысленны: первая
	// удаляет книги вместе с производными данными. Не даём им пересечься.
	if s.clear.isRunning() {
		http.Redirect(w, r, back+"&cache_err=busy", http.StatusSeeOther)
		return
	}

	res, err := st.ClearCachedMetadata(nil)
	if err != nil {
		s.log.Error("очистка кеша метаданных", "err", err)
		http.Redirect(w, r, back+"&cache_err=failed", http.StatusSeeOther)
		return
	}
	s.log.Info("кеш метаданных очищен",
		"books", res.Books, "annotations", res.Annotations,
		"translators", res.Translators, "covers", res.Covers,
		"cover_files", res.CoverFiles, "batches", res.Batches)

	// Результат показываем в плашке: без цифр непонятно, сработала ли кнопка
	// (на пустом кеше изменений нет, и это нормально).
	http.Redirect(w, r, back+"&cache_done=1&cb="+itoa64(res.Books)+"&cc="+itoa64(res.Covers),
		http.StatusSeeOther)
}
