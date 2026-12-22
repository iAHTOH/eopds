// Package resources собирает сведения о ресурсах контейнера или хоста:
// архитектура, ядра, квоты cgroup, память и место на диске. Нужен для
// «Проверить ресурсы» в настройках озвучки: серверный синтез Silero — самая
// тяжёлая операция EOPDS, и администратор должен видеть, что ему доступно.
package resources

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

// Snapshot — снимок ресурсов. Размеры в байтах, квоты — в ядрах.
type Snapshot struct {
	Arch              string  `json:"arch"`
	CPUs              int     `json:"cpus"`          // доступные процессоры (runtime.NumCPU)
	CPULimit          float64 `json:"cpu_limit"`     // квота cgroup в ядрах, 0 — не ограничено
	MemTotalBytes     int64   `json:"mem_total"`     // всего памяти у хоста (/proc/meminfo)
	MemAvailableBytes int64   `json:"mem_available"` // доступно хосту
	MemLimitBytes     int64   `json:"mem_limit"`     // лимит cgroup, 0 — не ограничено
	MemUsedBytes      int64   `json:"mem_used"`      // использовано в cgroup
	DiskPath          string  `json:"disk_path"`     // каталог, для которого считалось место
	DiskTotalBytes    int64   `json:"disk_total"`
	DiskFreeBytes     int64   `json:"disk_free"`
	CgroupVersion     int     `json:"cgroup_version"` // 1, 2 или 0 (не определена)
}

// Collect собирает снимок ресурсов. path — каталог для замера диска
// (обычно каталог конфигурации или каталог с моделями голосов).
// Ошибки чтения не считаются фатальными: чего не прочитали — остаётся нулём.
func Collect(path string) Snapshot {
	s := Snapshot{
		Arch: runtime.GOARCH,
		CPUs: runtime.NumCPU(),
	}
	readMeminfo(&s)
	readCgroup(&s)
	readDisk(&s, path)
	return s
}

// readMeminfo читает /proc/meminfo (MemTotal, MemAvailable).
func readMeminfo(s *Snapshot) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "MemTotal:"):
			s.MemTotalBytes = meminfoValue(line)
		case strings.HasPrefix(line, "MemAvailable:"):
			s.MemAvailableBytes = meminfoValue(line)
		}
	}
}

// meminfoValue разбирает строку «MemTotal:       16384000 kB».
func meminfoValue(line string) int64 {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	n, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	// В /proc/meminfo значения в килобайтах.
	return n * 1024
}

// readCgroup читает лимиты cgroup v2 (единая иерархия) или v1.
func readCgroup(s *Snapshot) {
	const root = "/sys/fs/cgroup"
	// cgroup v2: cpu.max = "max 100000" или "200000 100000".
	if raw, err := readTrim(filepath.Join(root, "cpu.max")); err == nil {
		s.CgroupVersion = 2
		s.CPULimit = parseCPUMax(raw)
		if v, err := readTrim(filepath.Join(root, "memory.max")); err == nil && v != "max" {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				s.MemLimitBytes = n
			}
		}
		if v, err := readTrim(filepath.Join(root, "memory.current")); err == nil {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				s.MemUsedBytes = n
			}
		}
		return
	}
	// cgroup v1: cpu/cpu.cfs_quota_us и cpu.cfs_period_us.
	if raw, err := readTrim(filepath.Join(root, "cpu", "cpu.cfs_quota_us")); err == nil {
		s.CgroupVersion = 1
		if quota, err := strconv.ParseInt(raw, 10, 64); err == nil && quota > 0 {
			period := int64(100000)
			if p, err := readTrim(filepath.Join(root, "cpu", "cpu.cfs_period_us")); err == nil {
				if n, err := strconv.ParseInt(p, 10, 64); err == nil && n > 0 {
					period = n
				}
			}
			s.CPULimit = float64(quota) / float64(period)
		}
		if v, err := readTrim(filepath.Join(root, "memory", "memory.limit_in_bytes")); err == nil {
			// v1 без лимита отдаёт огромное число (PAGE_COUNTER_MAX) — больше памяти хоста.
			if n, err := strconv.ParseInt(v, 10, 64); err == nil && (s.MemTotalBytes == 0 || n < s.MemTotalBytes*4) {
				s.MemLimitBytes = n
			}
		}
		if v, err := readTrim(filepath.Join(root, "memory", "memory.usage_in_bytes")); err == nil {
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				s.MemUsedBytes = n
			}
		}
	}
}

// parseCPUMax разбирает «quota period» из cpu.max: квота в ядрах.
// «max» означает отсутствие ограничения.
func parseCPUMax(raw string) float64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 || fields[0] == "max" {
		return 0
	}
	quota, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || quota <= 0 {
		return 0
	}
	period := 100000.0
	if len(fields) > 1 {
		if p, err := strconv.ParseFloat(fields[1], 64); err == nil && p > 0 {
			period = p
		}
	}
	return quota / period
}

// readDisk замеряет место на диске для каталога path (или его родителя,
// если каталога ещё нет).
func readDisk(s *Snapshot, path string) {
	if path == "" {
		path = "."
	}
	s.DiskPath = path
	probe := path
	for i := 0; i < 16; i++ {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(probe, &st); err != nil {
		return
	}
	total := int64(st.Blocks) * int64(st.Bsize)
	free := int64(st.Bavail) * int64(st.Bsize)
	s.DiskTotalBytes = total
	s.DiskFreeBytes = free
}

func readTrim(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}
