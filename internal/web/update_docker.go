package web

// Самообновление в контейнере (Docker OTA).
//
// В контейнере заменить бинарник на месте нельзя, поэтому обновление идёт
// через Docker: пересоздать собственный контейнер из нового образа.
// Библиотека go-selfupdater намеренно отказывается это делать (нужен доступ
// к Docker-сокету), поэтому OTA реализована отдельно — этот файл.
//
// Механика (как в nginx-ui):
//
//  1. Разобрать окружение нашего контейнера: метки compose (проект, service,
//     файл конфигурации, каталог), текущий образ и команды.
//  2. Запустить helper-контейнер из того же образа (по умолчанию
//     "docker:cli"), смонтировав в него Docker-сокет и каталог проекта,
//     с командой:
//     docker compose -f <файл> pull <service>
//     docker compose -f <файл> up -d --no-deps <service>
//  3. Helper живёт дольше нашего контейнера, поэтому пересоздание пройдёт
//     без него внутри. Новый контейнер поднимется на новом образе.
//
// Протокол ожидания: helper перед пересозданием создаёт файл
// <statusfile>=prepared; после успешного up — записывает результат
// (done/failed) с хвостом журнала. Наш процесс опрашивает этот файл:
//   - prepared — меняют (мы вот-вот будем пересозданы): отвечаем UI и ждём;
//   - done/failed — если мы дожили, значит пересоздание не сработало:
//     показываем ошибку и завершаем helper.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrDockerUnavailable — сокет недоступен или окружение не распознано.
var ErrDockerUnavailable = errors.New("admin: docker socket unavailable")

// ErrDockerRunning — обновление уже выполняется (одна операция за раз).
var ErrDockerRunning = errors.New("admin: docker update already in progress")

// ErrLocalImage — образ собран локально без репозитория: pull не поможет.
var ErrLocalImage = errors.New("admin: locally built image without repository")

// dockerEnv — разобранное окружение для OTA из Docker-контейнера.
type dockerEnv struct {
	// Project — имя compose-проекта (com.docker.compose.project).
	Project string
	// Service — имя сервиса в compose (com.docker.compose.service).
	Service string
	// ComposeFile — абсолютный путь к compose-файлу (как его видит хост).
	ComposeFile string
	// WorkingDir — каталог проекта на хосте (bind-mount для helper'а).
	WorkingDir string
	// ConfigHostDir — хостовый каталог, смонтированный в контейнер как
	// /config. Нужен helper'у, чтобы писать файлы статуса туда, откуда их
	// прочитает наш процесс.
	ConfigHostDir string
	// ContainerID — id нашего контейнера.
	ContainerID string
	// Image — образ, из которого мы запущены.
	Image string
	// TargetImage — образ после `compose pull` (метка compose.image).
	TargetImage string
	// Env — переменные окружения нашего контейнера.
	Env map[string]string
}

// dockerVersion описывает версию API Docker (только интересующие поля).
type dockerVersion struct {
	APIVersion string `json:"ApiVersion"`
}

// dockerContainerInfo — подмножество /containers/{id}/json.
type dockerContainerInfo struct {
	ID     string `json:"Id"`
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
		Env    []string          `json:"Env"`
	} `json:"Config"`
	// Mounts — смонтированные каталоги; нужны, чтобы найти хостовый путь
	// каталога конфигурации (/config) для helper'а.
	Mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	} `json:"Mounts"`
}

// dockerClient — минимальный клиент Docker API поверх unix-сокета.
// Использует stdlib, без внешних зависимостей: нужны только несколько
// эндпоинтов (версия, inspect, создание контейнера, запуск, удаление).
type dockerClient struct {
	client *http.Client
	host   string
	apiVer string
}

// newDockerClient создаёт клиент по DOCKER_HOST (unix:///path или tcp://host:port)
// и запрашивает у демона версию API. Возвращает ErrDockerUnavailable, если
// сокет/демон недоступны.
func newDockerClient() (*dockerClient, error) {
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	var transport http.RoundTripper
	base := "http://docker"
	switch {
	case strings.HasPrefix(host, "unix://"):
		path := strings.TrimPrefix(host, "unix://")
		if _, err := os.Stat(path); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrDockerUnavailable, err)
		}
		transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", path)
			},
		}
	case strings.HasPrefix(host, "tcp://"):
		base = "http://" + strings.TrimPrefix(host, "tcp://")
		transport = http.DefaultTransport
	default:
		base = host
		transport = http.DefaultTransport
	}
	// Таймаут — «короткий» по умолчанию (обычные запросы); скачивание
	// образа (pullImage) и его прогресс занимают минуты и идут с
	// собственным клиентом без общего таймаута — иначе Docker обрывает
	// передачу и слой не загружается («No such image» после «успешного» pull).
	c := &dockerClient{
		client: &http.Client{Transport: transport, Timeout: 15 * time.Second},
		host:   base,
	}
	if err := c.detectVersion(context.Background()); err != nil {
		return nil, err
	}
	return c, nil
}

// url собирает адрес эндпоинта с привязкой к версии API.
func (c *dockerClient) url(path string) string {
	return c.host + "/v" + c.apiVer + path
}

// detectVersion запрашивает /version и фиксирует APIVersion.
func (c *dockerClient) detectVersion(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.host+"/version", nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDockerUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: /version status %d", ErrDockerUnavailable, resp.StatusCode)
	}
	var v dockerVersion
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return fmt.Errorf("%w: %v", ErrDockerUnavailable, err)
	}
	if v.APIVersion == "" {
		return fmt.Errorf("%w: empty ApiVersion", ErrDockerUnavailable)
	}
	c.apiVer = v.APIVersion
	return nil
}

// inspect запрашивает данные контейнера.
func (c *dockerClient) inspect(ctx context.Context, id string) (*dockerContainerInfo, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/containers/"+id+"/json"), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("docker inspect: status %d", resp.StatusCode)
	}
	var info dockerContainerInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

// dockerCreateRequest — тело запроса на создание helper-контейнера.
type dockerCreateRequest struct {
	Image        string            `json:"Image"`
	Cmd          []string          `json:"Cmd"`
	Env          []string          `json:"Env,omitempty"`
	WorkingDir   string            `json:"WorkingDir,omitempty"`
	Labels       map[string]string `json:"Labels,omitempty"`
	AttachStdout bool              `json:"AttachStdout"`
	AttachStderr bool              `json:"AttachStderr"`
	HostConfig   dockerHostConfig  `json:"HostConfig"`
}

// dockerHostConfig — HostConfig helper'а: сокет и каталог проекта.
type dockerHostConfig struct {
	Binds      []string `json:"Binds"`
	AutoRemove bool     `json:"AutoRemove"`
}

// pullImage скачивает образ helper'а (POST /images/create). Нужен, если
// образа ещё нет локально: Docker Engine API не тянет образ при create
// (это делает CLI), поэтому без явного pull контейнер создаётся с ошибкой
// «404 No such image: docker:cli». Если загрузка не удалась, не считаем это
// фатальным — образ мог уже быть локально, и create всё равно сработает.
func (c *dockerClient) pullImage(ctx context.Context, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	q := url.Values{}
	q.Set("fromImage", ref)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.url("/images/create")+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	// Клиент без общего Timeout: передача слоёв длится минуты (единственный
	// ограничитель — контекст операции).
	pullClient := &http.Client{Transport: c.client.Transport}
	resp, err := pullClient.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrDockerUnavailable, err)
	}
	defer resp.Body.Close()
	// Ответ — поток прогресса (JSON-кадры); дочитываем и выбрасываем.
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker pull %s: status %d", ref, resp.StatusCode)
	}
	return nil
}

// createAndStart запускает helper-контейнер и возвращает его id.
func (c *dockerClient) createAndStart(ctx context.Context, req *dockerCreateRequest) (string, error) {
	// Клиент без общего таймаута: на свежем образе create/start включают
	// создание RW-слоя и распаковку (может занять минуты).
	client := &http.Client{Transport: c.client.Transport}
	defer client.CloseIdleConnections()
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.url("/containers/create"), strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(hreq)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&msg)
		return "", fmt.Errorf("docker create: status %d: %s", resp.StatusCode, msg.Message)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", errors.New("docker create: empty id")
	}
	sreq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.url("/containers/"+created.ID+"/start"), nil)
	if err != nil {
		return "", err
	}
	resp2, err := client.Do(sreq)
	if err != nil {
		return "", err
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent && resp2.StatusCode != http.StatusNotModified {
		return "", fmt.Errorf("docker start: status %d", resp2.StatusCode)
	}
	return created.ID, nil
}

// removeBestEffort удаляет helper-контейнер (если он ещё существует).
func (c *dockerClient) removeBestEffort(ctx context.Context, id string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		c.url("/containers/"+id+"?force=1"), nil)
	if err != nil {
		return
	}
	if resp, err := c.client.Do(req); err == nil {
		resp.Body.Close()
	}
}

// selfContainerID определяет id нашего контейнера по hostname/cgroup.
// В Docker hostname по умолчанию — короткий id контейнера.
func selfContainerID() (string, error) {
	if v := strings.TrimSpace(os.Getenv("EOPDS_SELF_CONTAINER_ID")); v != "" {
		return v, nil
	}
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "", errors.New("admin: cannot determine container id")
	}
	if len(h) == 12 && isHex(h) {
		return h, nil
	}
	if id := containerIDFromCgroup(); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("admin: cannot determine container id from hostname %q", h)
}

// containerIDFromCgroup разбирает /proc/self/cgroup (docker создаёт
// .../docker/<id> или .../system.slice/docker-<id>.scope).
func containerIDFromCgroup() string {
	b, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if i := strings.LastIndex(line, "docker-"); i >= 0 {
			rest := strings.TrimSuffix(line[i+len("docker-"):], ".scope")
			if len(rest) >= 12 && isHex(rest[:12]) {
				return rest[:12]
			}
		}
		if i := strings.LastIndex(line, "/docker/"); i >= 0 {
			rest := line[i+len("/docker/"):]
			if len(rest) >= 12 && isHex(rest[:12]) {
				return rest[:12]
			}
		}
	}
	return ""
}

// isHex проверяет, что строка состоит только из шестнадцатеричных цифр.
func isHex(s string) bool {
	if len(s) == 0 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

// loadDockerEnv собирает всё необходимое для OTA.
func loadDockerEnv(ctx context.Context, c *dockerClient) (*dockerEnv, error) {
	id, err := selfContainerID()
	if err != nil {
		return nil, err
	}
	info, err := c.inspect(ctx, id)
	if err != nil {
		return nil, err
	}
	labels := info.Config.Labels
	key := func(k string) string { return strings.TrimSpace(labels[k]) }
	env := &dockerEnv{
		Project:     key("com.docker.compose.project"),
		Service:     key("com.docker.compose.service"),
		ComposeFile: key("com.docker.compose.project.config_files"),
		WorkingDir:  key("com.docker.compose.project.working_dir"),
		ContainerID: info.ID,
		Image:       info.Config.Image,
		TargetImage: key("com.docker.compose.image"),
		Env:         parseEnvList(info.Config.Env),
	}
	if env.Project == "" || env.Service == "" || env.ComposeFile == "" {
		return nil, errors.New("admin: container is not managed by docker compose")
	}
	if env.WorkingDir == "" {
		if i := strings.LastIndex(env.ComposeFile, "/"); i > 0 {
			env.WorkingDir = env.ComposeFile[:i]
		}
	}
	// Хостовый каталог, соответствующий /config, — из списка монтирований.
	for _, m := range info.Mounts {
		if m.Destination == configDirInContainer() {
			env.ConfigHostDir = m.Source
			break
		}
	}
	if env.ConfigHostDir == "" {
		return nil, errors.New("admin: /config is not a bind mount; cannot share status with helper")
	}
	return env, nil
}

// configDirInContainer — каталог конфигурации внутри контейнера. Совпадает
// с EOPDS_CONFIG_DIR; используется для поиска его хостового пути в Mounts.
func configDirInContainer() string {
	if v := strings.TrimSpace(os.Getenv("EOPDS_CONFIG_DIR")); v != "" {
		return v
	}
	return "/config"
}

// imageHasRepository сообщает, что имя образа указывает на реестр
// (содержит «/»), т.е. образ можно получить через `docker compose pull`.
// Локальные сборки (eopds-go:test, eopds:dev, «<none>») репозитория не имеют.
func imageHasRepository(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || strings.HasPrefix(name, "<none>") {
		return false
	}
	// Отбрасываем тег, чтобы не спутать с репозиторием.
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name = name[:i]
	}
	return strings.Contains(name, "/")
}

// parseEnvList превращает ["K=V", ...] в карту.
func parseEnvList(list []string) map[string]string {
	m := make(map[string]string, len(list))
	for _, kv := range list {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

// shellQuote экранирует строку для безопасной передачи в sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// helperScript собирает sh-скрипт, который выполняется в helper-контейнере.
// statusPath/logPath — пути, как их видит helper (хостовые координаты,
// каталог проекта смонтирован по своему хостовому пути).
// composeFile — путь compose-файла, как его видит helper: каталог проекта
// монтируется по хостовому пути, поэтому абсолютный хостовый путь совпадает.
func (e *dockerEnv) helperScript(composeFile, statusPath, logPath string, pull bool) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -u\n")
	b.WriteString("umask 022\n")
	b.WriteString("status=" + shellQuote(statusPath) + "\n")
	b.WriteString("write_status() {\n")
	b.WriteString("  printf '%s\\n' \"$1\" " + shellQuote(instanceID) + " > \"$status.$$\" && mv -f \"$status.$$\" \"$status\"\n")
	b.WriteString("}\n")
	b.WriteString("{\n")
	b.WriteString("  cd " + shellQuote(e.WorkingDir) + " || { write_status failed; exit 1; }\n")
	if pull {
		b.WriteString("  write_status pulling || exit 1\n")
		b.WriteString("  COMPOSE_PROGRESS=json COMPOSE_ANSI=never docker compose -f " + shellQuote(composeFile) + " pull " + shellQuote(e.Service) + "\n")
		b.WriteString("  rc=$?\n")
		b.WriteString("  if [ $rc -ne 0 ]; then echo \"compose pull failed (rc=$rc)\"; write_status failed; exit 1; fi\n")
	}
	// prepared marks the transition from pulling the image to replacing the container.
	b.WriteString("  write_status prepared || exit 1\n")
	b.WriteString("  docker compose -f " + shellQuote(composeFile) + " up -d --no-deps " + shellQuote(e.Service) + "\n")
	b.WriteString("  rc=$?\n")
	b.WriteString("  if [ $rc -ne 0 ]; then echo \"compose up failed (rc=$rc)\"; write_status failed; exit 1; fi\n")
	b.WriteString("} > " + shellQuote(logPath) + " 2>&1\n")
	b.WriteString("write_status done\n")
	return b.String()
}

// otaStatus — состояние OTA-операции для UI/API.
type otaStatus struct {
	Phase    string       `json:"phase"`
	Origin   string       `json:"origin_instance,omitempty"`
	Message  string       `json:"message,omitempty"`
	Download *otaDownload `json:"download,omitempty"`
}

func (st otaStatus) active() bool {
	return st.Phase == "starting" || st.Phase == "pulling" || st.Phase == "prepared"
}

type otaDownload struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total,omitempty"`
}

// Пути файлов статуса, как их видит наш процесс: каталог конфигурации
// (bind-mount, общий с хостом). Helper видит тот же файл как
// <ConfigHostDir>/.ota-status — поэтому получает каталог конфигурации
// смонтированным по своему хостовому пути (см. startDockerOTA).
func otaLocalPaths() (string, string) {
	dir := configDirInContainer()
	return dir + "/.ota-status", dir + "/.ota-helper.log"
}

// otaHelperPaths возвращает хостовые пути тех же файлов для helper'а.
func (e *dockerEnv) otaHelperPaths() (string, string) {
	return e.ConfigHostDir + "/.ota-status", e.ConfigHostDir + "/.ota-helper.log"
}

// readOTAStatus accepts both the old one-line status and the current status
// with the instance that launched the update on the second line.
func readOTAStatus() otaStatus {
	statusFile, logFile := otaLocalPaths()
	b, err := os.ReadFile(statusFile)
	if err != nil {
		return otaStatus{Phase: "idle"}
	}
	fields := strings.SplitN(strings.TrimSpace(string(b)), "\n", 3)
	st := otaStatus{Phase: fields[0]}
	if len(fields) > 1 {
		st.Origin = strings.TrimSpace(fields[1])
	}
	switch st.Phase {
	case "starting", "pulling", "prepared", "done":
	case "failed":
		if len(fields) == 3 {
			st.Message = strings.TrimSpace(fields[2])
		} else {
			st.Message = otaLogTail(logFile)
		}
	default:
		return otaStatus{Phase: "idle"}
	}
	return st
}

// Only UI polling needs the helper's progress stream.
func readOTAStatusWithProgress() otaStatus {
	st := readOTAStatus()
	if st.Phase == "pulling" {
		_, logFile := otaLocalPaths()
		st.Download = readOTADownload(logFile)
	}
	return st
}

// writeOTAStatus replaces the shared file even if the previous helper owned it.
func writeOTAStatus(phase, message string) error {
	statusFile, _ := otaLocalPaths()
	f, err := os.CreateTemp(filepath.Dir(statusFile), ".ota-status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := fmt.Fprintf(f, "%s\n%s\n%s\n", phase, instanceID, message)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), statusFile)
}

func otaLogTail(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	const logTailBytes = 16 << 10
	if _, err := f.Seek(max(0, info.Size()-logTailBytes), io.SeekStart); err != nil {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, logTailBytes))
	return tailLines(string(b), 8)
}

func readOTADownload(path string) *otaDownload {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	// Use a complete history to retain sizes for already downloaded layers.
	const maxProgressLogBytes = 4 << 20
	info, err := f.Stat()
	if err != nil || info.Size() > maxProgressLogBytes {
		return nil
	}
	return parseOTADownload(io.LimitReader(f, maxProgressLogBytes))
}

func parseOTADownload(r io.Reader) *otaDownload {
	type layer struct {
		current, total int64
		complete       bool
	}
	layers := make(map[string]layer)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		var event struct {
			ID      string `json:"id"`
			Text    string `json:"text"`
			Current int64  `json:"current"`
			Total   int64  `json:"total"`
		}
		if json.Unmarshal(scanner.Bytes(), &event) != nil || event.ID == "" {
			continue
		}
		l := layers[event.ID]
		switch event.Text {
		case "Pulling fs layer", "Waiting", "Preparing":
		case "Downloading", "Verifying Checksum":
			if event.Total > 0 && !l.complete {
				l.total = event.Total
				l.current = min(max(l.current, event.Current), l.total)
			}
		case "Download complete", "Already exists", "Pull complete", "Extracting":
			l.complete = true
			l.current = l.total
		default:
			continue
		}
		layers[event.ID] = l
	}
	if scanner.Err() != nil || len(layers) == 0 {
		return nil
	}
	result := &otaDownload{}
	knownTotal := true
	for _, l := range layers {
		result.Current += l.current
		result.Total += l.total
		if l.total == 0 && !l.complete {
			knownTotal = false
		}
	}
	if !knownTotal {
		result.Total = 0
	}
	return result
}

// tailLines возвращает последние n строк.
func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// updateInContainer сообщает, работает ли процесс в контейнере.
func updateInContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	if v := os.Getenv("IN_CONTAINER"); v == "1" || v == "true" {
		return true
	}
	return false
}

// dockerOTAEnabled сообщает, доступна ли OTA в текущем окружении:
// процесс в контейнере, Docker-сокет смонтирован и id контейнера
// определим. Дешёвая проверка (без запроса к демону) — вызывается при
// каждом рендере страницы настроек.
func (s *Server) dockerOTAEnabled() bool {
	if !updateInContainer() {
		return false
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_DOCKER")); v == "0" {
		return false
	}
	// Проверяем наличие сокета (DOCKER_HOST может указывать на tcp).
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(host, "unix://") {
		if _, err := os.Stat(strings.TrimPrefix(host, "unix://")); err != nil {
			return false
		}
	}
	if _, err := selfContainerID(); err != nil {
		return false
	}
	return true
}

// startDockerOTA запускает OTA: проверяет окружение, создаёт helper и
// возвращает окружение. Блокировку otaMu снимает watchOTA по завершении.
func (s *Server) startDockerOTA(ctx context.Context, pull bool) (*dockerEnv, error) {
	if !s.otaMu.TryLock() {
		return nil, ErrDockerRunning
	}
	c, err := newDockerClient()
	if err != nil {
		s.otaMu.Unlock()
		return nil, err
	}
	env, err := loadDockerEnv(ctx, c)
	if err != nil {
		s.otaMu.Unlock()
		return nil, err
	}
	// Локальная сборка без репозитория: `compose pull` не изменит образ.
	// Признак — имя образа без репозитория (например, "eopds-go:test" или
	// "<none>"): у опубликованного образа в имени есть "/" (registry/repo).
	// Метка com.docker.compose.image содержит digest, поэтому по ней судить
	// нельзя.
	if !imageHasRepository(env.Image) {
		s.otaMu.Unlock()
		return nil, ErrLocalImage
	}
	helperImage := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_DOCKER_IMAGE"))
	if helperImage == "" {
		helperImage = "docker:cli"
	}
	// Helper видит файлы статуса по хостовым путям каталога конфигурации.
	statusPath, logPath := env.otaHelperPaths()
	// Каталог проекта монтируется по своему хостовому пути, поэтому
	// env.ComposeFile, полученный из метки compose, доступен как есть.
	script := env.helperScript(env.ComposeFile, statusPath, logPath, pull)

	if err := writeOTAStatus("starting", ""); err != nil {
		s.otaMu.Unlock()
		return nil, fmt.Errorf("OTA: write status: %w", err)
	}
	req := &dockerCreateRequest{
		Image: helperImage,
		Cmd:   []string{"sh", "-c", script},
		Labels: map[string]string{
			"io.eopds.ota": "1",
			"io.eopds.for": env.ContainerID,
		},
		AttachStdout: true,
		AttachStderr: true,
		HostConfig: dockerHostConfig{
			// Каталог проекта — для compose (по хостовому пути, чтобы
			// env.ComposeFile существовал); каталог конфигурации — файлы
			// статуса по тем же хостовым путям, что видим мы; сокет —
			// управление Docker.
			Binds: []string{
				env.WorkingDir + ":" + env.WorkingDir,
				env.ConfigHostDir + ":" + env.ConfigHostDir,
				env.ConfigHostDir + ":" + configDirInContainer(),
				"/var/run/docker.sock:/var/run/docker.sock",
			},
			AutoRemove: true,
		},
	}
	// Engine API не скачивает образ при create — тянем helper заранее.
	// Иначе на хосте без образа получаем «404 No such image: docker:cli».
	pullErr := c.pullImage(ctx, helperImage)
	if pullErr != nil {
		s.log.Warn("OTA: загрузка образа helper", "image", helperImage, "err", pullErr)
	}
	helperID, err := c.createAndStart(ctx, req)
	if err != nil {
		// Если образ так и не появился локально — причина именно в pull:
		// отдаём её, иначе пользователь видит только «No such image».
		reason := err.Error()
		if pullErr != nil && strings.Contains(err.Error(), "No such image") {
			reason += " (скачать образ helper не удалось: " + pullErr.Error() + ")"
		}
		writeOTAStatus("failed", reason)
		s.otaMu.Unlock()
		return nil, errors.New(reason)
	}
	s.log.Info("запущен helper обновления", "helper", shortID(helperID), "service", env.Service)
	go s.watchOTA(c, helperID)
	return env, nil
}

// watchOTA опрашивает статус-файл операции.
//   - prepared — helper вот-вот выполнит up -d: нас пересоздадут, процесс
//     завершится по SIGTERM от Docker. Сами ничего не закрываем и helper не
//     трогаем: если пересоздание по какой-то причине не случится, процесс
//     должен продолжить работать с живой БД (иначе уйдём в /install).
//   - done — helper завершился (контейнер, возможно, не пересоздавался):
//     операция окончена.
//   - failed — ошибка, показываем журнал helper'а.
func (s *Server) watchOTA(c *dockerClient, helperID string) {
	defer s.otaMu.Unlock()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	deadline := time.Now().Add(10 * time.Minute)
	preparedLogged := false
	for time.Now().Before(deadline) {
		<-ticker.C
		st := readOTAStatus()
		switch st.Phase {
		case "prepared":
			// Пересоздание выполняет helper через `up -d`; нас остановит
			// Docker. Только логируем переход.
			if !preparedLogged {
				s.log.Info("OTA: helper готов пересоздать контейнер, ждём остановки процесса")
				preparedLogged = true
			}
			continue
		case "done", "failed":
			s.log.Info("OTA: helper завершён", "phase", st.Phase)
			c.removeBestEffort(context.Background(), helperID)
			return
		}
	}
	writeOTAStatus("failed", "превышено время ожидания обновления (10 мин)")
	s.log.Warn("OTA: таймаут ожидания helper'а")
	c.removeBestEffort(context.Background(), helperID)
}

// shortID обрезает id контейнера до 12 символов (как docker ps).
func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
