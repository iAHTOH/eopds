package logx

import "testing"

// countingString — значение, которое считает обращения к String().
// Нужен, чтобы доказать: у выключенного логгера аргументы не форматируются.
type countingString struct{ calls *int }

func (c countingString) String() string {
	*c.calls++
	return "значение"
}

// Даже выключенный журнал замедлит горячий цикл, если форматировать сообщение до фильтрации.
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
