package walk

import (
	"testing"
)

// Веб-сканер передаёт Workers=0, чтобы использовать все доступные ядра.
func TestWorkersZeroMeansNumCPU(t *testing.T) {
	if got := normalizeWorkers(0); got != numCPU() {
		t.Fatalf("Workers=0 -> %d, ожидалось %d (NumCPU)", got, numCPU())
	}
	if numCPU() < 1 {
		t.Fatalf("numCPU() = %d, должно быть >= 1", numCPU())
	}
}

func TestWorkersExplicitKept(t *testing.T) {
	for _, want := range []int{1, 2, 8} {
		if got := normalizeWorkers(want); got != want {
			t.Errorf("Workers=%d -> %d, ожидалось без изменений", want, got)
		}
	}
}

func TestWorkersNegativeClamped(t *testing.T) {
	if got := normalizeWorkers(-5); got != numCPU() {
		t.Errorf("Workers=-5 -> %d, ожидалось %d (NumCPU)", got, numCPU())
	}
}
