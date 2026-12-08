package walk

import (
	"testing"
)

// TestWorkersZeroMeansNumCPU — Workers: 0 означает «по числу ядер», а не 1.
//
// Регрессия, найденная на стенде: веб-сканер передаёт Workers: 0 и ожидает
// автоподбор (комментарий в scansvc.Options так и гласит), а walk.Run
// трактовал 0 как один воркер. На 32-ядерном NAS 713 тысяч книг разбирались
// в один поток 1 ч 35 мин. Тест фиксирует контракт, чтобы это не повторилось.
func TestWorkersZeroMeansNumCPU(t *testing.T) {
	if got := normalizeWorkers(0); got != numCPU() {
		t.Fatalf("Workers=0 -> %d, ожидалось %d (NumCPU)", got, numCPU())
	}
	if numCPU() < 1 {
		t.Fatalf("numCPU() = %d, должно быть >= 1", numCPU())
	}
}

// TestWorkersExplicitKept — явное положительное число воркеров сохраняется.
func TestWorkersExplicitKept(t *testing.T) {
	for _, want := range []int{1, 2, 8} {
		if got := normalizeWorkers(want); got != want {
			t.Errorf("Workers=%d -> %d, ожидалось без изменений", want, got)
		}
	}
}

// TestWorkersNegativeClamped — отрицательное значение не ломает запуск:
// даёт автоподбор (как 0), а не панику и не 0 воркеров.
func TestWorkersNegativeClamped(t *testing.T) {
	if got := normalizeWorkers(-5); got != numCPU() {
		t.Errorf("Workers=-5 -> %d, ожидалось %d (NumCPU)", got, numCPU())
	}
}
