// Package cron разбирает расписание в формате cron (пять полей) и
// считает ближайший запуск.
//
// Поля: минута (0-59), час (0-23), день месяца (1-31), месяц (1-12),
// день недели (0-6, 0 — воскресенье; 7 — тоже воскресенье). В поле
// допустимы «*», число, список «1,15», диапазон «1-5» и шаг «*/10» или
// «1-5/2».
//
// Если заданы и день месяца, и день недели (оба не «*»), день подходит,
// когда совпадает любой из них, — как в классическом cron.
package cron

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Field — поле выражения, в котором нашлась ошибка.
type Field string

const (
	FieldCount   Field = "count"  // не пять полей
	FieldMinute  Field = "minute" // минута
	FieldHour    Field = "hour"   // час
	FieldDay     Field = "dom"    // день месяца
	FieldMonth   Field = "month"  // месяц
	FieldWeekday Field = "dow"    // день недели
	FieldSyntax  Field = "syntax" // не число, не диапазон, не шаг
	FieldNever   Field = "never"  // такого дня не бывает (30 февраля)
)

// ParseError — ошибка разбора: в каком поле и почему.
type ParseError struct {
	Field  Field
	Reason string
}

func (e *ParseError) Error() string { return string(e.Field) + ": " + e.Reason }

// Schedule — разобранное расписание.
type Schedule struct {
	spec     string
	minutes  []int
	hours    []int
	days     []int
	months   []int
	weekdays []int
	daysAll  bool
	weekAll  bool
}

type bounds struct{ min, max int }

var (
	boundsMinute  = bounds{0, 59}
	boundsHour    = bounds{0, 23}
	boundsDay     = bounds{1, 31}
	boundsMonth   = bounds{1, 12}
	boundsWeekday = bounds{0, 7} // 7 = воскресенье, приводится к 0
)

// Parse разбирает выражение из пяти полей. Пустое выражение — ошибка:
// «расписание выключено» — это отсутствие расписания, а не пустое поле.
func Parse(spec string) (Schedule, error) {
	var s Schedule
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return s, &ParseError{FieldCount, fmt.Sprintf("нужно 5 полей, получено %d", len(fields))}
	}
	var err error
	if s.minutes, err = parseField(fields[0], boundsMinute, FieldMinute); err != nil {
		return s, err
	}
	if s.hours, err = parseField(fields[1], boundsHour, FieldHour); err != nil {
		return s, err
	}
	if s.days, err = parseField(fields[2], boundsDay, FieldDay); err != nil {
		return s, err
	}
	if s.months, err = parseField(fields[3], boundsMonth, FieldMonth); err != nil {
		return s, err
	}
	week, err := parseField(fields[4], boundsWeekday, FieldWeekday)
	if err != nil {
		return s, err
	}
	// 7 — то же воскресенье, что и 0.
	for i, v := range week {
		if v == 7 {
			week[i] = 0
		}
	}
	s.weekdays = uniqSorted(week)
	s.daysAll = fields[2] == "*"
	s.weekAll = fields[4] == "*"
	s.spec = strings.Join(fields, " ")
	// Такого дня не бывает (30 февраля и подобное) — сразу отказ, иначе
	// расписание молча никогда бы не сработало.
	if s.Next(time.Now()).IsZero() {
		return s, &ParseError{FieldDay, "такой даты не бывает ни в одном году"}
	}
	return s, nil
}

// String возвращает выражение с нормализованными пробелами.
func (s Schedule) String() string { return s.spec }

// parseField разбирает одно поле: список элементов, каждый — «*», число,
// диапазон или шаг по ним.
func parseField(text string, b bounds, field Field) ([]int, error) {
	set := make(map[int]bool)
	for _, part := range strings.Split(text, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, &ParseError{field, "пустой элемент списка"}
		}
		step := 1
		if i := strings.IndexByte(part, '/'); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return nil, &ParseError{field, "шаг должен быть положительным числом: " + part}
			}
			step = n
			part = part[:i]
		}
		var lo, hi int
		switch {
		case part == "*":
			lo, hi = b.min, b.max
		case strings.Contains(part, "-"):
			ab := strings.SplitN(part, "-", 2)
			a, err1 := strconv.Atoi(ab[0])
			z, err2 := strconv.Atoi(ab[1])
			if err1 != nil || err2 != nil {
				return nil, &ParseError{field, "диапазон должен быть из чисел: " + part}
			}
			if a > z {
				return nil, &ParseError{field, fmt.Sprintf("начало диапазона %d больше конца %d", a, z)}
			}
			lo, hi = a, z
		default:
			n, err := strconv.Atoi(part)
			if err != nil {
				return nil, &ParseError{field, "не число: " + part}
			}
			if step != 1 {
				return nil, &ParseError{field, "шаг допустим только со «*» или диапазоном: " + part}
			}
			lo, hi = n, n
		}
		if lo < b.min || hi > b.max {
			return nil, &ParseError{field, fmt.Sprintf("%d вне диапазона %d-%d", lo, b.min, b.max)}
		}
		for v := lo; v <= hi; v += step {
			set[v] = true
		}
	}
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out, nil
}

func uniqSorted(in []int) []int {
	set := make(map[int]bool, len(in))
	for _, v := range in {
		set[v] = true
	}
	out := make([]int, 0, len(set))
	for v := range set {
		out = append(out, v)
	}
	sort.Ints(out)
	return out
}

func has(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// dayMatches — подходит ли день. Если заданы и день месяца, и день
// недели, хватает совпадения любого (как в cron).
func (s Schedule) dayMatches(t time.Time) bool {
	dom := has(s.days, t.Day())
	dow := has(s.weekdays, int(t.Weekday()))
	switch {
	case s.daysAll && s.weekAll:
		return true
	case s.daysAll:
		return dow
	case s.weekAll:
		return dom
	default:
		return dom || dow
	}
}

// Next возвращает ближайшую минуту строго после after, попавшую в
// расписание. Ноль — если такой минуты нет в пределах пяти лет (например,
// 30 февраля), а также для незаполненного расписания.
func (s Schedule) Next(after time.Time) time.Time {
	if len(s.minutes) == 0 || len(s.hours) == 0 {
		return time.Time{}
	}
	loc := after.Location()
	// Слот в ту же минуту не считается: он уже наступил.
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(6, 0, 0)
	for t.Before(limit) {
		if !has(s.months, int(t.Month())) {
			t = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc).AddDate(0, 1, 0)
			continue
		}
		if !s.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
			continue
		}
		if !has(s.hours, t.Hour()) {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, loc)
			continue
		}
		if !has(s.minutes, t.Minute()) {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}
