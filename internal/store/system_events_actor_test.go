package store

import (
	"context"
	"testing"
)

func TestSystemEventsByActor(t *testing.T) {
	st := newTestStore(t)
	ctx := context.Background()
	for _, e := range []SystemEvent{
		{TS: 1, Category: "auth.login", Actor: "alice"},
		{TS: 2, Category: "book.download", Actor: "bob", Args: map[string]string{"book": "Чужая"}},
		{TS: 3, Category: "book.download", Actor: "alice", Args: map[string]string{"book": "Маугли"}},
		{TS: 4, Category: "book.rate", Actor: "alice", Args: map[string]string{"stars": "4.5"}},
	} {
		if err := st.AddSystemEvent(ctx, e, 0); err != nil {
			t.Fatalf("add event: %v", err)
		}
	}

	evs, err := st.SystemEventsByActor(ctx, "alice", 100)
	if err != nil {
		t.Fatalf("SystemEventsByActor: %v", err)
	}
	if len(evs) != 3 {
		t.Fatalf("events = %d, want 3", len(evs))
	}
	for i, want := range []int64{4, 3, 1} {
		if evs[i].TS != want || evs[i].Actor != "alice" {
			t.Errorf("evs[%d] = %+v, want TS %d actor alice", i, evs[i], want)
		}
	}
	if evs[0].Args["stars"] != "4.5" {
		t.Errorf("args не развернулись: %+v", evs[0].Args)
	}

	limited, err := st.SystemEventsByActor(ctx, "alice", 1)
	if err != nil || len(limited) != 1 || limited[0].TS != 4 {
		t.Fatalf("limited = %+v, err %v; want только последнее событие", limited, err)
	}
	empty, err := st.SystemEventsByActor(ctx, "nobody", 10)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty = %+v, err %v; want пусто", empty, err)
	}
}
