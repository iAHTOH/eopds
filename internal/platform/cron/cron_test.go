package cron

import (
	"testing"
	"time"
)

// Разбор выражения и ближайший запуск.
func TestNext(t *testing.T) {
	// Понедельник, 23 декабря 2026, 13:50:58 UTC.
	base := time.Date(2026, 12, 23, 13, 50, 58, 0, time.UTC)
	cases := []struct {
		spec string
		want time.Time
	}{
		{"0 3 * * *", time.Date(2026, 12, 24, 3, 0, 0, 0, time.UTC)},
		{"50 13 * * *", time.Date(2026, 12, 24, 13, 50, 0, 0, time.UTC)},
		{"0 */6 * * *", time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)},
		{"*/10 * * * *", time.Date(2026, 12, 23, 14, 0, 0, 0, time.UTC)},
		{"30 2 * * 0", time.Date(2026, 12, 27, 2, 30, 0, 0, time.UTC)}, // воскресенье
		{"30 2 * * 7", time.Date(2026, 12, 27, 2, 30, 0, 0, time.UTC)}, // 7 — тоже воскресенье
		{"0 4 1 * *", time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)},
		{"0 4 1,15 * *", time.Date(2027, 1, 1, 4, 0, 0, 0, time.UTC)},
		{"5 6 * * 1-5", time.Date(2026, 12, 24, 6, 5, 0, 0, time.UTC)},
		{"0 0 29 2 *", time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC)}, // високосный
		{"15 10 * 1 *", time.Date(2027, 1, 1, 10, 15, 0, 0, time.UTC)},
		// День месяца и день недели вместе: хватает любого совпадения.
		{"0 5 25 * 0", time.Date(2026, 12, 25, 5, 0, 0, 0, time.UTC)},
	}
	for _, c := range cases {
		s, err := Parse(c.spec)
		if err != nil {
			t.Errorf("разбор %q: %v", c.spec, err)
			continue
		}
		if got := s.Next(base); !got.Equal(c.want) {
			t.Errorf("%q: следующий запуск %s, ожидался %s", c.spec, got, c.want)
		}
	}
}

// Незаполненное расписание и дата, которой не бывает, — ноль.
func TestNextEmpty(t *testing.T) {
	if got := (Schedule{}).Next(time.Now()); !got.IsZero() {
		t.Errorf("пустое расписание: %s", got)
	}
	// 30 февраля: разбор отказывает, потому что такой даты не бывает.
	if _, err := Parse("0 0 30 2 *"); err == nil {
		t.Error("30 февраля принято как расписание")
	}
}

// Ошибки разбора: поле и причина.
func TestParseErrors(t *testing.T) {
	cases := []struct {
		spec  string
		field Field
	}{
		{"", FieldCount},
		{"0 3 * *", FieldCount},
		{"0 3 * * * *", FieldCount},
		{"60 3 * * *", FieldMinute},
		{"0 24 * * *", FieldHour},
		{"0 3 32 * *", FieldDay},
		{"0 3 * 13 *", FieldMonth},
		{"0 3 * * 8", FieldWeekday},
		{"a 3 * * *", FieldMinute},
		{"0-5-9 3 * * *", FieldMinute},
		{"5-1 3 * * *", FieldMinute},
		{"*/0 3 * * *", FieldMinute},
		{"5/10 3 * * *", FieldMinute},
		{"1,,2 3 * * *", FieldMinute},
	}
	for _, c := range cases {
		_, err := Parse(c.spec)
		if err == nil {
			t.Errorf("%q: ошибки не было", c.spec)
			continue
		}
		pe, ok := err.(*ParseError)
		if !ok {
			t.Errorf("%q: ошибка не того типа: %T", c.spec, err)
			continue
		}
		if pe.Field != c.field {
			t.Errorf("%q: поле %q, ожидалось %q (%v)", c.spec, pe.Field, c.field, err)
		}
	}
}

// Выражение с лишними пробелами сохраняется в нормализованном виде.
func TestString(t *testing.T) {
	s, err := Parse("  0   3 *  *  * ")
	if err != nil {
		t.Fatal(err)
	}
	if s.String() != "0 3 * * *" {
		t.Errorf("String: %q", s.String())
	}
}
