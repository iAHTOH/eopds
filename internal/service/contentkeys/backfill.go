// Package contentkeys дозаполняет ключи содержимого книг в фоне.
//
// Зачем: ключ (internal/media/contentkey) появился позже самих книг, и у
// старых записей, а также у книг из INPX-индекса, он пуст. Скан считает
// ключ только для новых и изменившихся файлов, поэтому остальные
// досчитываются здесь: порциями, в фоне, не мешая работе библиотеки.
//
// Каждая порция читает только края файла (или заголовок записи в ZIP),
// так что накладные расходы малы; пауза между порциями не даёт занять
// диск целиком.
package contentkeys

import (
	"context"
	"time"

	"github.com/iAHTOH/eopds/internal/store"
)

// Options настраивает фоновое дозаполнение.
type Options struct {
	// Batch — сколько книг разбирать за одну порцию (0 = 200).
	Batch int
	// Pause — пауза между порциями (0 = 2 с).
	Pause time.Duration
	// StartDelay — задержка перед началом (0 = без задержки): чтобы не
	// спорить за диск с разогревом после старта контейнера.
	StartDelay time.Duration
	// OnProgress вызывается после каждой порции (done — сколько книг
	// просмотрено, total — сколько книг без ключа на начало работы).
	OnProgress func(done, total int)
}

// Run досчитывает ключи, пока есть книги без ключа, и возвращает суммарную
// статистику. Завершается сам, если оставшиеся книги прочитать не удалось
// (файлов нет на диске): иначе цикл повторял бы одно и то же.
func Run(ctx context.Context, st store.Store, opts Options) (store.ContentKeyStats, error) {
	var agg store.ContentKeyStats
	if opts.Batch <= 0 {
		opts.Batch = 200
	}
	if opts.Pause <= 0 {
		opts.Pause = 2 * time.Second
	}
	if opts.StartDelay > 0 {
		select {
		case <-ctx.Done():
			return agg, ctx.Err()
		case <-time.After(opts.StartDelay):
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return agg, err
		}
		before, err := st.ContentKeysPending(ctx)
		if err != nil {
			return agg, err
		}
		if before == 0 {
			return agg, nil
		}
		var progress func(done, total int)
		if opts.OnProgress != nil {
			progress = func(done, _ int) {
				opts.OnProgress(int(agg.Processed)+done, int(agg.Total))
			}
		}
		agg.Total = before
		stats, err := st.BackfillContentKeys(ctx, opts.Batch, progress)
		if err != nil {
			return agg, err
		}
		agg.Processed += stats.Processed
		agg.Keyed += stats.Keyed
		agg.Duplicates += stats.Duplicates
		agg.Missing += stats.Missing
		agg.Errors += stats.Errors

		after, err := st.ContentKeysPending(ctx)
		if err != nil {
			return agg, err
		}
		if after == 0 {
			return agg, nil
		}
		if after >= before {
			// Прогресса нет: оставшиеся книги прочитать не удалось
			// (файлов нет или они недоступны). Повторять бессмысленно.
			return agg, nil
		}
		select {
		case <-ctx.Done():
			return agg, ctx.Err()
		case <-time.After(opts.Pause):
		}
	}
}
