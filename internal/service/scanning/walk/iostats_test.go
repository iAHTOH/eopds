package walk

import (
	"os"
	"strconv"
	"strings"
)

// ioStat — счётчики ввода-вывода процесса из /proc/self/io.
//
// rchar считает все байты, прочитанные через read/pread (включая попадания
// в page cache), syscr — число вызовов. Именно syscr и rchar показывают,
// что разбор читает данные мелкими порциями, даже когда диск не загружен.
type ioStat struct {
	rchar int64
	syscr int64
}

// ioStats читает /proc/self/io. Вне Linux возвращает нули: тест тогда
// ничего не проверяет, но и не падает.
func ioStats() ioStat {
	b, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return ioStat{}
	}
	var st ioStat
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		v, _ := strconv.ParseInt(f[1], 10, 64)
		switch f[0] {
		case "rchar:":
			st.rchar = v
		case "syscr:":
			st.syscr = v
		}
	}
	return st
}
