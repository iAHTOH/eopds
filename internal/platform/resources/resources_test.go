package resources

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCollect(t *testing.T) {
	dir := t.TempDir()
	s := Collect(dir)
	if s.Arch != runtime.GOARCH {
		t.Errorf("Arch = %q, ожидалось %q", s.Arch, runtime.GOARCH)
	}
	if s.CPUs <= 0 {
		t.Errorf("CPUs = %d, ожидалось больше нуля", s.CPUs)
	}
	if s.DiskPath != dir {
		t.Errorf("DiskPath = %q, ожидалось %q", s.DiskPath, dir)
	}
	if s.DiskTotalBytes <= 0 {
		t.Errorf("DiskTotalBytes = %d, ожидалось больше нуля", s.DiskTotalBytes)
	}
	if s.DiskFreeBytes <= 0 || s.DiskFreeBytes > s.DiskTotalBytes {
		t.Errorf("DiskFreeBytes = %d при общем %d", s.DiskFreeBytes, s.DiskTotalBytes)
	}
	if runtime.GOOS == "linux" {
		if s.MemTotalBytes <= 0 {
			t.Errorf("MemTotalBytes = %d, ожидалось больше нуля", s.MemTotalBytes)
		}
		if s.MemAvailableBytes <= 0 || s.MemAvailableBytes > s.MemTotalBytes {
			t.Errorf("MemAvailableBytes = %d при общем %d", s.MemAvailableBytes, s.MemTotalBytes)
		}
	}
}

func TestCollectMissingDir(t *testing.T) {
	// Несуществующий каталог: место считается для ближайшего существующего
	// родителя, ошибки нет.
	missing := filepath.Join(t.TempDir(), "нет", "такого", "каталога")
	s := Collect(missing)
	if s.DiskTotalBytes <= 0 {
		t.Errorf("DiskTotalBytes = %d для отсутствующего каталога", s.DiskTotalBytes)
	}
}

func TestMeminfoValue(t *testing.T) {
	cases := []struct {
		line string
		want int64
	}{
		{"MemTotal:       16384000 kB", 16384000 * 1024},
		{"MemAvailable:    8192000 kB", 8192000 * 1024},
		{"MemTotal:", 0},
		{"MemTotal: abc kB", 0},
	}
	for _, tc := range cases {
		if got := meminfoValue(tc.line); got != tc.want {
			t.Errorf("meminfoValue(%q) = %d, ожидалось %d", tc.line, got, tc.want)
		}
	}
}

func TestParseCPUMax(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{"max 100000", 0},
		{"", 0},
		{"200000 100000", 2},
		{"150000 100000", 1.5},
		{"50000", 0.5},
		{"bad 100000", 0},
	}
	for _, tc := range cases {
		if got := parseCPUMax(tc.raw); got != tc.want {
			t.Errorf("parseCPUMax(%q) = %v, ожидалось %v", tc.raw, got, tc.want)
		}
	}
}

func TestReadDiskFallback(t *testing.T) {
	// Пустой путь заменяется текущим каталогом.
	s := Collect("")
	if s.DiskTotalBytes <= 0 {
		t.Errorf("DiskTotalBytes = %d для пустого пути", s.DiskTotalBytes)
	}
}

func TestReadTrim(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "value")
	if err := os.WriteFile(p, []byte("  42\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readTrim(p)
	if err != nil || got != "42" {
		t.Errorf("readTrim = %q, %v", got, err)
	}
	if _, err := readTrim(filepath.Join(dir, "нет")); err == nil {
		t.Error("ожидалась ошибка для отсутствующего файла")
	}
}
