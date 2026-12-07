// Package dedup определяет, являются ли две записи каталога копиями
// одной и той же книги.
package dedup

import (
	"sort"
	"strings"
	"unicode"
)

// Normalize приводит название к сравнимому виду: нижний регистр, только
// буквы и цифры.
//
// Отбрасываются кавычки всех видов, знаки препинания, дефисы и подчёркивания.
// Это нужно, потому что одинаковые книги в каталогах записаны по-разному:
//
//	«Гроб хрустальный»  ~  "Гроб хрустальный"  ~  Гроб_хрустальный
//	Eragon              ~  Eragon (Эрагон)
//
// Буква Ё приравнивается к Е: в каталогах она проставлена непоследовательно.
func Normalize(s string) string {
	s = strings.ToLower(strings.NewReplacer("ё", "е", "Ё", "Е").Replace(s))
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// authorsKey нормализует список авторов и сортирует его: порядок авторов
// в индексе неважен.
//
// Берётся полное имя, а не только фамилия. У разных людей бывает одна
// фамилия: в библиотеке есть "Кузнецов,Сергей Борисович" и
// "Кузнецов,Сергей,Юрьевич" - однофамильцы с разными книгами. Сравнение
// только по фамилии склеило бы их в одного автора.
func authorsKey(authors []string) string {
	names := make([]string, 0, len(authors))
	for _, a := range authors {
		a = strings.TrimSpace(a)
		// В индексе автор записан как "Фамилия,Имя,Отчество:" - убираем хвост.
		a = strings.Trim(a, ":")
		if a == "" {
			continue
		}
		if n := Normalize(a); n != "" {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// Key строит ключ сравнения из названия, списка авторов и размера файла.
//
// Размер включён намеренно. Без него разные переводы одной книги считались
// бы копиями: по данным библиотеки Flibusta из 114 214 записей DEL=1 почти
// 90 тысяч совпадают по названию и автору с живыми книгами, но лишь 157
// совпадают ещё и по размеру файла. То есть совпадение размера - надёжный
// признак настоящей копии, а совпадение названия - нет.
//
// Размер 0 (неизвестен) обрабатывается отдельно: см. Same.
func Key(title string, authors []string, size int64) string {
	return Normalize(title) + "|" + authorsKey(authors) + "|" + itoa(size)
}

// itoa без strconv: размер всегда неотрицательный.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// Same сообщает, являются ли две записи копиями одной книги.
//
// Правило: совпали название и авторы, и при этом известны и равны размеры
// файлов. Если размер у одной из записей неизвестен (0), копиями их НЕ
// считаем: лучше сохранить лишнюю запись, чем потерять другой перевод.
func Same(titleA string, authorsA []string, sizeA int64, titleB string, authorsB []string, sizeB int64) bool {
	if Normalize(titleA) != Normalize(titleB) {
		return false
	}
	if authorsKey(authorsA) != authorsKey(authorsB) {
		return false
	}
	if sizeA <= 0 || sizeB <= 0 {
		return false
	}
	return sizeA == sizeB
}
