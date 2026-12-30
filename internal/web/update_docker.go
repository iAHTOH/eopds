package web

// Docker OTA восстанавливает параметры Compose по меткам текущего контейнера.
// Вспомогательный контейнер с Docker-сокетом выполняет pull и up -d --no-deps для сервиса.
// Перед пересозданием он пишет prepared, а после up записывает done или failed.
// Если исходный процесс получил итоговый статус, его контейнер не был заменён.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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

const (
	dockerPullTimeout    = 15 * time.Minute
	dockerCreateTimeout  = 2 * time.Minute
	dockerStartTimeout   = 2 * time.Minute
	dockerRemoveTimeout  = 30 * time.Second
	dockerInspectTimeout = 10 * time.Second
	otaWatchTimeout      = 10 * time.Minute
)

// otaWatchInterval — период опроса статуса helper'а (переменная для тестов).
var otaWatchInterval = 2 * time.Second

type dockerEnv struct {
	// Project — имя compose-проекта (com.docker.compose.project).
	Project string
	// Service — имя сервиса в compose (com.docker.compose.service).
	Service string
	// Порядок файлов важен: последующие файлы переопределяют предыдущие.
	ComposeFiles []string
	EnvFiles     []string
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
	// OperationID — уникальный идентификатор текущей операции OTA: helper
	// пишет его в статус, а watcher сверяет перед принятием итога.
	OperationID string
}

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
	State struct {
		Running bool   `json:"Running"`
		Status  string `json:"Status"`
	} `json:"State"`
}

// dockerClient использует Docker API по Unix-сокету или TCP, заданному в DOCKER_HOST.
type dockerClient struct {
	client *http.Client
	host   string
	apiVer string
}

// newDockerClient запрашивает версию API. Недоступный Docker даёт ErrDockerUnavailable.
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
	// Обычные запросы ограничены 15 секундами. Docker может скачивать слои несколько минут.
	c := &dockerClient{
		client: &http.Client{Transport: transport, Timeout: 15 * time.Second},
		host:   base,
	}
	if err := c.detectVersion(context.Background()); err != nil {
		return nil, err
	}
	return c, nil
}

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

func (c *dockerClient) inspect(ctx context.Context, id string) (*dockerContainerInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, dockerInspectTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.url("/containers/"+url.PathEscape(id)+"/json"), nil)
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

// dockerContainerListItem — подмножество /containers/json.
type dockerContainerListItem struct {
	ID     string            `json:"Id"`
	State  string            `json:"State"`
	Labels map[string]string `json:"Labels"`
}

// liveOTAHelper ищет запущенный helper-контейнер OTA для указанного
// контейнера приложения по меткам io.eopds.ota=1 и io.eopds.for=<containerID>.
func (c *dockerClient) liveOTAHelper(ctx context.Context, containerID string) (string, bool, error) {
	if c == nil || c.client == nil || containerID == "" {
		return "", false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, dockerInspectTimeout)
	defer cancel()
	filters, err := json.Marshal(map[string][]string{
		"label": {"io.eopds.ota=1", "io.eopds.for=" + containerID},
	})
	if err != nil {
		return "", false, err
	}
	q := url.Values{}
	q.Set("all", "1")
	q.Set("filters", string(filters))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/containers/json")+"?"+q.Encode(), nil)
	if err != nil {
		return "", false, err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false, fmt.Errorf("docker list: status %d", resp.StatusCode)
	}
	var items []dockerContainerListItem
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		return "", false, err
	}
	for _, it := range items {
		if it.Labels["io.eopds.ota"] != "1" || it.Labels["io.eopds.for"] != containerID {
			continue
		}
		switch it.State {
		case "running":
			return it.ID, true, nil
		case "":
			// Некоторые совместимые API не отдают State в списке: уточняем.
			info, ierr := c.inspect(ctx, it.ID)
			if ierr == nil && info.State.Running {
				return it.ID, true, nil
			}
		}
	}
	return "", false, nil
}

// findLiveOTAHelper проверяет наличие живого helper'а для нашего контейнера.
// Недоступный Docker считается отсутствием helper'а (в этом окружении и
// запустить новую OTA нельзя); прикладные ошибки list API возвращаются.
func findLiveOTAHelper(ctx context.Context) (string, bool, error) {
	id, err := selfContainerID()
	if err != nil {
		return "", false, nil
	}
	c, err := newDockerClient()
	if err != nil {
		if errors.Is(err, ErrDockerUnavailable) {
			slog.Debug("OTA: Docker недоступен при проверке helper'а", "err", err)
			return "", false, nil
		}
		return "", false, err
	}
	return c.liveOTAHelper(ctx, id)
}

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
	Mounts     []dockerMount `json:"Mounts"`
	AutoRemove bool          `json:"AutoRemove"`
}

type dockerMount struct {
	Type     string `json:"Type"`
	Source   string `json:"Source"`
	Target   string `json:"Target"`
	ReadOnly bool   `json:"ReadOnly"`
}

// Docker Engine не скачивает образ при создании контейнера, поэтому pullImage делает это явно.
func (c *dockerClient) pullImage(ctx context.Context, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, dockerPullTimeout)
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
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("docker pull %s: status %d", ref, resp.StatusCode)
	}
	// Docker при ошибке pull нередко возвращает 200 OK с JSON-кадром
	// {"error":...}/{"errorDetail":{"message":...}} или обрывает поток.
	// Разбираем весь поток прогресса и считаем успехом только корректный
	// завершённый поток без ошибок.
	type pullEvent struct {
		Error       string          `json:"error"`
		ErrorDetail json.RawMessage `json:"errorDetail"`
	}
	dec := json.NewDecoder(resp.Body)
	sawEvent := false
	for {
		var ev pullEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("docker pull %s: чтение ответа: %w", ref, err)
		}
		sawEvent = true
		if msg := pullEventError(ev.Error, ev.ErrorDetail); msg != "" {
			return fmt.Errorf("docker pull %s: %s", ref, msg)
		}
	}
	if !sawEvent {
		return fmt.Errorf("docker pull %s: пустой ответ демона", ref)
	}
	return nil
}

func pullEventError(errText string, detail json.RawMessage) string {
	if s := strings.TrimSpace(errText); s != "" {
		return s
	}
	if len(detail) == 0 || string(detail) == "null" {
		return ""
	}
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(detail, &obj) == nil && strings.TrimSpace(obj.Message) != "" {
		return strings.TrimSpace(obj.Message)
	}
	var raw string
	if json.Unmarshal(detail, &raw) == nil && strings.TrimSpace(raw) != "" {
		return strings.TrimSpace(raw)
	}
	return strings.Trim(strings.TrimSpace(string(detail)), `"`)
}

// createAndStart запускает helper-контейнер и возвращает его id.
func (c *dockerClient) createAndStart(ctx context.Context, req *dockerCreateRequest) (string, error) {
	// Клиент без общего таймаута: на свежем образе create/start включают
	// создание RW-слоя и распаковку (может занять минуты). Каждый вызов
	// ограничен собственным таймаутом операции.
	client := &http.Client{Transport: c.client.Transport}
	defer client.CloseIdleConnections()
	body, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	createCtx, cancelCreate := context.WithTimeout(ctx, dockerCreateTimeout)
	defer cancelCreate()
	hreq, err := http.NewRequestWithContext(createCtx, http.MethodPost,
		c.url("/containers/create"), strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	hreq.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(hreq)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusCreated {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&msg)
		resp.Body.Close()
		return "", fmt.Errorf("docker create: status %d: %s", resp.StatusCode, msg.Message)
	}
	var created struct {
		ID string `json:"Id"`
	}
	err = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if err != nil {
		return "", err
	}
	if created.ID == "" {
		return "", errors.New("docker create: empty id")
	}
	cancelCreate()

	startCtx, cancelStart := context.WithTimeout(ctx, dockerStartTimeout)
	defer cancelStart()
	sreq, err := http.NewRequestWithContext(startCtx, http.MethodPost,
		c.url("/containers/"+url.PathEscape(created.ID)+"/start"), nil)
	if err != nil {
		c.removeBestEffort(context.WithoutCancel(ctx), created.ID)
		return "", err
	}
	resp2, err := client.Do(sreq)
	if err != nil {
		c.removeBestEffort(context.WithoutCancel(ctx), created.ID)
		return "", err
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusNoContent && resp2.StatusCode != http.StatusNotModified {
		c.removeBestEffort(context.WithoutCancel(ctx), created.ID)
		return "", fmt.Errorf("docker start: status %d", resp2.StatusCode)
	}
	return created.ID, nil
}

// removeBestEffort удаляет helper-контейнер (если он ещё существует).
func (c *dockerClient) removeBestEffort(ctx context.Context, id string) {
	if c == nil || c.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, dockerRemoveTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete,
		c.url("/containers/"+url.PathEscape(id)+"?force=1"), nil)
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
		WorkingDir:  key("com.docker.compose.project.working_dir"),
		ContainerID: info.ID,
		Image:       info.Config.Image,
		TargetImage: key("com.docker.compose.image"),
		Env:         parseEnvList(info.Config.Env),
	}
	files := key("com.docker.compose.project.config_files")
	if env.Project == "" || env.Service == "" || files == "" {
		return nil, errors.New("admin: container is not managed by docker compose")
	}
	if env.WorkingDir == "" {
		first, _, _ := strings.Cut(files, ",")
		env.WorkingDir = filepath.Dir(strings.TrimSpace(first))
	}
	env.WorkingDir = filepath.Clean(env.WorkingDir)
	if !filepath.IsAbs(env.WorkingDir) || env.WorkingDir == "/" {
		return nil, errors.New("OTA: некорректный каталог проекта Compose")
	}
	env.ComposeFiles, err = composePaths(env.WorkingDir, files)
	if err != nil {
		return nil, fmt.Errorf("OTA: файлы Compose: %w", err)
	}
	env.EnvFiles, err = composePaths(env.WorkingDir, key("com.docker.compose.project.environment_file"))
	if err != nil {
		return nil, fmt.Errorf("OTA: файлы окружения Compose: %w", err)
	}
	// Хостовый каталог, соответствующий /config, — из списка монтирований.
	for _, m := range info.Mounts {
		if m.Destination == configDirInContainer() {
			env.ConfigHostDir = m.Source
			break
		}
	}
	if !filepath.IsAbs(env.ConfigHostDir) || filepath.Clean(env.ConfigHostDir) == "/" {
		return nil, errors.New("admin: /config is not a bind mount; cannot share status with helper")
	}
	return env, nil
}

// Compose записывает пути в метки через запятую. Нельзя пропускать даже
// один файл: иначе при пересоздании изменятся параметры сервиса.
func composePaths(dir, label string) ([]string, error) {
	if label == "" {
		return nil, nil
	}
	paths := strings.Split(label, ",")
	for i, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" || path == "-" || strings.ContainsAny(path, "\x00\r\n") {
			return nil, fmt.Errorf("некорректный путь №%d", i+1)
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		paths[i] = filepath.Clean(path)
		if paths[i] == "/" {
			return nil, errors.New("нельзя монтировать корень хоста")
		}
	}
	return paths, nil
}

// Mounts в отличие от Binds не создаёт каталог, если исходный файл исчез.
// Внешние файлы (например, global.env в OMV) открываем по одному, без
// доступа к соседним проектам. Запись нужна только в каталог статуса и сокет.
func (e *dockerEnv) helperMounts() []dockerMount {
	const socket = "/var/run/docker.sock"
	mounts := []dockerMount{
		{Type: "bind", Source: socket, Target: socket},
		{Type: "bind", Source: e.ConfigHostDir, Target: e.ConfigHostDir},
	}
	if e.WorkingDir != e.ConfigHostDir {
		mounts = append(mounts, dockerMount{Type: "bind", Source: e.WorkingDir, Target: e.WorkingDir, ReadOnly: true})
	}
	if target := configDirInContainer(); target != e.ConfigHostDir && target != e.WorkingDir {
		mounts = append(mounts, dockerMount{Type: "bind", Source: e.ConfigHostDir, Target: target})
	}
	seen := map[string]bool{}
	for _, list := range [][]string{e.ComposeFiles, e.EnvFiles} {
		for _, path := range list {
			if seen[path] || strings.HasPrefix(path, e.WorkingDir+"/") || strings.HasPrefix(path, e.ConfigHostDir+"/") {
				continue
			}
			mounts = append(mounts, dockerMount{Type: "bind", Source: path, Target: path, ReadOnly: true})
			seen[path] = true
		}
	}
	return mounts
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

// helperScript использует хостовые пути к Compose, статусу и журналу, доступные через bind mounts.
func (e *dockerEnv) helperScript(statusPath, logPath string, pull bool) string {
	opID := e.OperationID
	if opID == "" {
		opID = instanceID
	}
	compose := "docker compose"
	for _, path := range e.ComposeFiles {
		compose += " -f " + shellQuote(path)
	}
	for _, path := range e.EnvFiles {
		compose += " --env-file " + shellQuote(path)
	}
	if e.Project != "" {
		compose += " -p " + shellQuote(e.Project) + " --project-directory " + shellQuote(e.WorkingDir)
	}
	service := shellQuote(e.Service)
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	b.WriteString("set -u\n")
	// Helper и приложение работают под разными UID (root и eopds 1000), а
	// файлы статуса/журнала общие через bind mount. umask 022 оставляет их
	// читаемыми приложению; umask 077 делал .ota-status недоступным.
	b.WriteString("umask 022\n")
	b.WriteString("status=" + shellQuote(statusPath) + "\n")
	b.WriteString("write_status() {\n")
	// Формат: фаза, origin процесса, пустое сообщение, id операции.
	b.WriteString("  printf '%s\\n%s\\n\\n%s\\n' \"$1\" " + shellQuote(instanceID) + " " + shellQuote(opID) + " > \"$status.$$\" && mv -f \"$status.$$\" \"$status\"\n")
	b.WriteString("}\n")
	b.WriteString("{\n")
	b.WriteString("  cd " + shellQuote(e.WorkingDir) + " || { write_status failed; exit 1; }\n")
	if pull {
		// Не трогаем чужой проект или сервис с несколькими репликами.
		b.WriteString("  current=$(" + compose + " ps -q " + service + ") || { write_status failed; exit 1; }\n")
		b.WriteString("  if [ \"$current\" != " + shellQuote(e.ContainerID) + " ]; then echo 'OTA: Compose указывает на другой контейнер'; write_status failed; exit 1; fi\n")
		b.WriteString("  write_status pulling || exit 1\n")
		b.WriteString("  COMPOSE_PROGRESS=json COMPOSE_ANSI=never " + compose + " pull " + service + "\n")
		b.WriteString("  rc=$?\n")
		b.WriteString("  if [ $rc -ne 0 ]; then echo \"compose pull failed (rc=$rc)\"; write_status failed; exit 1; fi\n")
	}
	// prepared marks the transition from pulling the image to replacing the container.
	b.WriteString("  write_status prepared || exit 1\n")
	b.WriteString("  " + compose + " up -d --no-deps " + service + "\n")
	b.WriteString("  rc=$?\n")
	b.WriteString("  if [ $rc -ne 0 ]; then echo \"compose up failed (rc=$rc)\"; write_status failed; exit 1; fi\n")
	if pull {
		b.WriteString("  updated=$(" + compose + " ps -q " + service + ") || { write_status failed; exit 1; }\n")
		b.WriteString("  if [ -z \"$updated\" ] || [ \"$updated\" = \"$current\" ]; then echo 'OTA: контейнер не заменён. Проверьте тег образа в Compose (например, :latest).'; write_status failed; exit 1; fi\n")
	}
	b.WriteString("} > " + shellQuote(logPath) + " 2>&1\n")
	b.WriteString("write_status done\n")
	return b.String()
}

type otaStatus struct {
	Phase       string       `json:"phase"`
	Origin      string       `json:"origin_instance,omitempty"`
	Message     string       `json:"message,omitempty"`
	Download    *otaDownload `json:"download,omitempty"`
	OperationID string       `json:"operation_id,omitempty"`
	// readErr отделяет ошибку доступа/чтения файла статуса от настоящей
	// фазы failed: watcher не должен принимать такую ошибку за итог helper'а.
	readErr error
}

func (st otaStatus) active() bool {
	return st.Phase == "helper" || st.Phase == "starting" || st.Phase == "pulling" || st.Phase == "prepared"
}

type otaDownload struct {
	Current int64 `json:"current"`
	Total   int64 `json:"total,omitempty"`
}

// Процесс и helper используют общий каталог конфигурации для статуса и журнала OTA.
func otaLocalPaths() (string, string) {
	dir := configDirInContainer()
	return dir + "/.ota-status", dir + "/.ota-helper.log"
}

// otaHelperPaths возвращает хостовые пути тех же файлов для helper'а.
func (e *dockerEnv) otaHelperPaths() (string, string) {
	return e.ConfigHostDir + "/.ota-status", e.ConfigHostDir + "/.ota-helper.log"
}

// readOTAStatus accepts both the old status format and the current one:
// фаза, origin процесса, сообщение, id операции (четыре строки).
func readOTAStatus() otaStatus {
	statusFile, logFile := otaLocalPaths()
	b, err := os.ReadFile(statusFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return otaStatus{Phase: "idle"}
		}
		slog.Warn("OTA: не удалось прочитать статус", "path", statusFile, "err", err)
		return otaStatus{
			Phase:   "failed",
			Message: "не удалось прочитать статус OTA: " + err.Error(),
			readErr: err,
		}
	}
	fields := strings.SplitN(strings.TrimSpace(string(b)), "\n", 4)
	st := otaStatus{Phase: fields[0]}
	if len(fields) > 1 {
		st.Origin = strings.TrimSpace(fields[1])
	}
	if len(fields) > 3 {
		st.OperationID = strings.TrimSpace(fields[3])
	}
	switch st.Phase {
	case "helper", "starting", "pulling", "prepared", "done":
	case "failed":
		if len(fields) >= 3 {
			st.Message = strings.TrimSpace(fields[2])
		}
		if st.Message == "" {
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

// ResetStaleOTAStatus сбрасывает зависший активный статус OTA
// от предыдущего процесса. Если helper той
// операции ещё жив (например, процесс перезапустился во время pull), статус
// сохраняется: следующий запуск OTA увидит живой helper и не создаст второй.
func ResetStaleOTAStatus() error {
	st := readOTAStatus()
	if !st.active() {
		return nil
	}
	// Проверяем через Docker API: контейнер helper'а живёт отдельно от
	// приложения и мог пережить перезапуск процесса.
	ctx, cancel := context.WithTimeout(context.Background(), dockerInspectTimeout)
	defer cancel()
	helperID, alive, err := findLiveOTAHelper(ctx)
	if err != nil {
		slog.Warn("OTA: проверка активного helper'а", "err", err)
		return fmt.Errorf("OTA: проверка активного helper'а: %w", err)
	}
	if alive {
		slog.Info("OTA: helper предыдущей операции ещё работает, статус сохранён", "helper", shortID(helperID))
		return nil
	}
	statusFile, _ := otaLocalPaths()
	if err := os.Remove(statusFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// writeOTAStatus записывает статус текущего процесса без id операции
// (используется для служебных/legacy-записей и тестов).
func writeOTAStatus(phase, message string) error {
	return writeOTAStatusFor("", phase, message)
}

// writeOTAStatusFor заменяет общий файл статуса, сохраняя origin процесса и
// уникальный идентификатор операции. Сообщение приводится к одной строке:
// формат файла построчный (фаза, origin, сообщение, id операции).
func writeOTAStatusFor(opID, phase, message string) error {
	statusFile, _ := otaLocalPaths()
	message = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(message)
	f, err := os.CreateTemp(filepath.Dir(statusFile), ".ota-status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := fmt.Fprintf(f, "%s\n%s\n%s\n%s\n", phase, instanceID, message, opID)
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

func tailLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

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
	return dockerOTAIssue() == ""
}

func dockerOTAIssue() string {
	if !updateInContainer() {
		return "outside"
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_DOCKER")); v == "0" {
		return "disabled"
	}
	// Проверяем наличие сокета (DOCKER_HOST может указывать на tcp).
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if host == "" {
		host = "unix:///var/run/docker.sock"
	}
	if strings.HasPrefix(host, "unix://") {
		if info, err := os.Stat(strings.TrimPrefix(host, "unix://")); err != nil || info.Mode()&os.ModeSocket == 0 {
			return "no_socket"
		}
	}
	if _, err := selfContainerID(); err != nil {
		return "no_id"
	}
	return ""
}

// startDockerOTA запускает OTA: проверяет окружение, создаёт helper и
// возвращает окружение. Блокировку otaMu снимает watchOTA по завершении.
func (s *Server) startDockerOTA(ctx context.Context, pull bool) (*dockerEnv, error) {
	return s.startDockerOTAWithResult(ctx, pull, nil)
}

func (s *Server) startDockerOTAWithResult(ctx context.Context, pull bool, onResult func(phase, message string)) (*dockerEnv, error) {
	if !s.otaMu.TryLock() {
		return nil, ErrDockerRunning
	}
	// Владение мьютексом передаётся watchOTA только после успешного запуска;
	// при ошибке или панике до этого момента defer гарантированно освободит его.
	unlock := true
	defer func() {
		if unlock {
			s.otaMu.Unlock()
		}
	}()
	c, err := newDockerClient()
	if err != nil {
		return nil, err
	}
	env, err := loadDockerEnv(ctx, c)
	if err != nil {
		return nil, err
	}
	// Если helper предыдущей операции ещё работает (например, процесс
	// перезапустился во время pull), не запускаем второй и не трогаем статус.
	liveHelper, alive, err := c.liveOTAHelper(ctx, env.ContainerID)
	if err != nil {
		return nil, fmt.Errorf("OTA: проверка активного helper'а: %w", err)
	}
	if alive {
		s.log.Warn("OTA: helper уже работает", "helper", shortID(liveHelper))
		return nil, ErrDockerRunning
	}
	// Проверяем имя исходного образа для pull. Метка com.docker.compose.image может хранить digest.
	if !imageHasRepository(env.Image) {
		return nil, ErrLocalImage
	}
	helperImage := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_DOCKER_IMAGE"))
	if helperImage == "" {
		helperImage = "docker:cli"
	}
	opID := newInstanceID()
	env.OperationID = opID
	// Helper видит файлы статуса по хостовым путям каталога конфигурации.
	statusPath, logPath := env.otaHelperPaths()
	script := env.helperScript(statusPath, logPath, pull)

	if err := writeOTAStatusFor(opID, "helper", ""); err != nil {
		return nil, fmt.Errorf("OTA: write status: %w", err)
	}
	req := &dockerCreateRequest{
		Image: helperImage,
		Cmd:   []string{"sh", "-c", script},
		Labels: map[string]string{
			"io.eopds.ota": "1",
			"io.eopds.for": env.ContainerID,
			"io.eopds.op":  opID,
		},
		AttachStdout: true,
		AttachStderr: true,
		HostConfig: dockerHostConfig{
			Mounts:     env.helperMounts(),
			AutoRemove: true,
		},
	}
	// Engine API не скачивает образ при create — тянем helper заранее.
	// Ошибку pull не игнорируем: иначе можно запустить helper со старым
	// локальным образом или принять оборванный поток за успех.
	if pullErr := c.pullImage(ctx, helperImage); pullErr != nil {
		s.log.Warn("OTA: загрузка образа helper", "image", helperImage, "err", pullErr)
		_ = writeOTAStatusFor(opID, "failed", "загрузка образа helper не удалась: "+pullErr.Error())
		return nil, fmt.Errorf("OTA: загрузка образа helper: %w", pullErr)
	}
	if err := writeOTAStatusFor(opID, "starting", ""); err != nil {
		return nil, fmt.Errorf("OTA: запись статуса запуска: %w", err)
	}
	helperID, err := c.createAndStart(ctx, req)
	if err != nil {
		reason := err.Error()
		_ = writeOTAStatusFor(opID, "failed", reason)
		return nil, errors.New(reason)
	}
	s.log.Info("запущен helper обновления", "helper", shortID(helperID), "service", env.Service)
	unlock = false
	if !s.GoBackground(func() { s.watchOTAWithOperation(c, helperID, opID, onResult) }) {
		unlock = true
		_ = writeOTAStatusFor(opID, "failed", "остановка приложения")
		return nil, errors.New("OTA: остановка приложения")
	}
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
func (s *Server) watchOTA(c *dockerClient, helperID string, onResult func(phase, message string)) {
	s.watchOTAWithOperation(c, helperID, "", onResult)
}

// otaStatusForOperation проверяет, что статус записан для нашей операции:
// origin должен совпадать с текущим процессом, а id операции — с нашим
// (пустой id допускается для legacy-статусов, записанных writeOTAStatus).
func otaStatusForOperation(st otaStatus, opID string) bool {
	if st.readErr != nil || st.Origin != instanceID {
		return false
	}
	if opID == "" {
		return true
	}
	return st.OperationID == "" || st.OperationID == opID
}

func (s *Server) watchOTAWithOperation(c *dockerClient, helperID, opID string, onResult func(phase, message string)) {
	defer s.otaMu.Unlock()
	writeStatus := func(phase, message string) error {
		if opID != "" {
			return writeOTAStatusFor(opID, phase, message)
		}
		return writeOTAStatus(phase, message)
	}
	notified := false
	notify := func(phase, message string) {
		if notified || onResult == nil {
			return
		}
		notified = true
		func() {
			defer func() {
				if r := recover(); r != nil && s.log != nil {
					s.log.Error("OTA: паника обработчика результата", "panic", r)
				}
			}()
			onResult(phase, message)
		}()
	}
	// Паника внутри watcher не должна навсегда занимать otaMu и оставлять
	// операцию в активной фазе.
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("внутренняя ошибка OTA: %v", r)
			if s.log != nil {
				s.log.Error("OTA: паника наблюдателя", "panic", r)
			}
			_ = writeStatus("failed", msg)
			notify("failed", msg)
		}
	}()

	ctx := s.appContext()
	ticker := time.NewTicker(otaWatchInterval)
	defer ticker.Stop()
	deadline := time.Now().Add(otaWatchTimeout)
	preparedLogged := false
	readErrLogged := false
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			if s.log != nil {
				s.log.Info("OTA: наблюдение остановлено")
			}
			return
		case <-ticker.C:
		}
		st := readOTAStatus()
		if st.readErr != nil {
			if !readErrLogged && s.log != nil {
				s.log.Warn("OTA: чтение статуса", "err", st.readErr)
				readErrLogged = true
			}
		} else {
			switch st.Phase {
			case "done", "failed":
				if !otaStatusForOperation(st, opID) {
					if s.log != nil {
						s.log.Warn("OTA: пропущен статус чужой операции",
							"phase", st.Phase, "origin", st.Origin, "operation", st.OperationID)
					}
					break
				}
				if s.log != nil {
					s.log.Info("OTA: helper завершён", "phase", st.Phase)
				}
				c.removeBestEffort(context.Background(), helperID)
				notify(st.Phase, st.Message)
				return
			case "prepared":
				// Пересоздание выполняет helper через `up -d`; нас остановит
				// Docker. Только логируем переход.
				if otaStatusForOperation(st, opID) && !preparedLogged && s.log != nil {
					s.log.Info("OTA: helper готов пересоздать контейнер, ждём остановки процесса")
					preparedLogged = true
				}
			}
		}
		// Если helper умер до записи итогового статуса, не ждём 10 минут.
		inspectCtx, cancelInspect := context.WithTimeout(ctx, dockerInspectTimeout)
		info, inspectErr := c.inspect(inspectCtx, helperID)
		cancelInspect()
		if inspectErr != nil {
			if !isDockerNotFound(inspectErr) {
				continue
			}
			// Контейнер уже удалён (AutoRemove) — перечитываем статус: helper
			// мог успеть записать done/failed перед выходом.
			if final := readOTAStatus(); final.readErr == nil &&
				(final.Phase == "done" || final.Phase == "failed") &&
				otaStatusForOperation(final, opID) {
				c.removeBestEffort(context.Background(), helperID)
				notify(final.Phase, final.Message)
				return
			}
			msg := "helper завершился, не записав итоговый статус"
			if s.log != nil {
				s.log.Warn("OTA: "+msg, "err", inspectErr)
			}
			_ = writeStatus("failed", msg)
			c.removeBestEffort(context.Background(), helperID)
			notify("failed", msg)
			return
		}
		if !info.State.Running {
			if final := readOTAStatus(); final.readErr == nil &&
				(final.Phase == "done" || final.Phase == "failed") &&
				otaStatusForOperation(final, opID) {
				c.removeBestEffort(context.Background(), helperID)
				notify(final.Phase, final.Message)
				return
			}
			msg := "helper завершился, не записав итоговый статус"
			if s.log != nil {
				s.log.Warn("OTA: " + msg)
			}
			_ = writeStatus("failed", msg)
			c.removeBestEffort(context.Background(), helperID)
			notify("failed", msg)
			return
		}
	}
	msg := "превышено время ожидания обновления (10 мин)"
	_ = writeStatus("failed", msg)
	if s.log != nil {
		s.log.Warn("OTA: таймаут ожидания helper'а")
	}
	c.removeBestEffort(context.Background(), helperID)
	notify("failed", msg)
}

func isDockerNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "status 404") || strings.Contains(msg, "No such container")
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
