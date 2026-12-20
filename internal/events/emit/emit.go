// Package emit записывает JSON Lines, сериализуя обращения параллельных воркеров.
package emit

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"

	meta "github.com/iAHTOH/eopds/internal/media/metadata"
)

// Emitter пишет JSON Lines в заданный writer (обычно os.Stdout).
type Emitter struct {
	mu          sync.Mutex
	w           *bufio.Writer
	err         error
	writeRecord func(meta.Record)
}

func New(w io.Writer) *Emitter {
	return &Emitter{w: bufio.NewWriterSize(w, 64*1024)}
}

// NewRecords forwards records directly to a callback, serialized across workers.
func NewRecords(write func(meta.Record)) *Emitter {
	return &Emitter{writeRecord: write}
}

// Write сериализует и записывает одну запись. Потокобезопасно.
// Ошибки записи запоминаются: если запись «сломалась» (например, приёмник
// закрылся), дальнейшие записи игнорируются, чтобы не засорять вывод.
func (e *Emitter) Write(r meta.Record) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return
	}
	if e.writeRecord != nil {
		e.writeRecord(r)
		return
	}
	b, err := json.Marshal(r)
	if err != nil {
		e.err = err
		return
	}
	if _, err := e.w.Write(b); err != nil {
		e.err = err
		return
	}
	if err := e.w.WriteByte('\n'); err != nil {
		e.err = err
	}
}

// Flush сбрасывает буфер. Вызывать перед завершением процесса.
func (e *Emitter) Flush() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return e.err
	}
	if e.w == nil {
		return nil
	}
	return e.w.Flush()
}
