package logx

import "testing"

// countingString — значение, которое считает обращения к String().
// Нужен, чтобы доказать: у выключенного логгера аргументы не форматируются.
type countingString struct{ calls *int }

func (c countingString) String() string {
	*c.calls++
	return "значение"
}

// TestNilLoggerDoesNotFormat — выключенный логгер обязан выйти ДО
// форматирования строки.
//
// Это не косметика: сканер вызывает Debugf на каждую книгу (сотни тысяч
// вызовов), и если строка собирается даже при выключенном выводе, то
// «отключённая отладка» продолжает тратить CPU и создавать аллокации.
func TestNilLoggerDoesNotFormat(t *testing.T) {
	calls := 0
	v := countingString{calls: &calls}
	l := Nil()

	l.Debugf("scan", "книга %s", v)
	l.Infof("scan", "книга %s", v)
	l.Warnf("scan", "книга %s", v)
	l.Errorf("scan", "книга %s", v)

	if calls != 0 {
		t.Fatalf("аргументы форматировались %d раз при выключенном журнале, ожидалось 0", calls)
	}
	if !l.EnabledOff() {
		t.Error("EnabledOff должен сообщать true для Nil()")
	}
	if l.Enabled(LevelError) {
		t.Error("выключенный логгер не должен считать включённым даже LevelError")
	}
}

// TestLevelFiltersBeforeFormatting — при уровне выше сообщения аргументы
// тоже не форматируются.
func TestLevelFiltersBeforeFormatting(t *testing.T) {
	calls := 0
	v := countingString{calls: &calls}
	l := New(LevelWarn)

	l.Debugf("scan", "книга %s", v) // debug < warn: не должен печататься
	l.Infof("scan", "книга %s", v)  // info < warn: не должен печататься

	if calls != 0 {
		t.Fatalf("аргументы форматировались %d раз ниже уровня, ожидалось 0", calls)
	}
}

// TestParseLevel — разбор уровней из строки.
func TestParseLevel(t *testing.T) {
	cases := map[string]Level{
		"error":   LevelError,
		"warn":    LevelWarn,
		"warning": LevelWarn,
		"info":    LevelInfo,
		"":        LevelInfo,
		"debug":   LevelDebug,
		"DEBUG":   LevelDebug,
		"мусор":   LevelInfo,
	}
	for in, want := range cases {
		if got := ParseLevel(in); got != want {
			t.Errorf("ParseLevel(%q) = %v, ожидалось %v", in, got, want)
		}
	}
}
