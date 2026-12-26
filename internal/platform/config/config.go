// Package config загружает настройки по приоритету: ENV, config.json, старый db.json, значения по умолчанию.
// ResolveLibraryPath сопоставляет хостовый EOPDS_HOST_LIB с контейнерным EOPDS_ROOT_LIB.
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type DBType string

const (
	DBPostgres DBType = "postgres"
	DBSQLite   DBType = "sqlite"
)

// AdminConfig — корневой администратор, задаваемый конфигом.
//
// PasswordHash хранится в формате auth.HashPassword (PBKDF2-SHA256), чтобы
// файл был безопасен для бэкапа. Поле Password (plain) допустимо только для
// ручного заполнения: при старте оно хешируется и переносится в PasswordHash.
type AdminConfig struct {
	Username     string `json:"username"`
	Email        string `json:"email,omitempty"`
	PasswordHash string `json:"password_hash,omitempty"`
	Password     string `json:"password,omitempty"`
}

type Config struct {
	// БД.
	DBType     DBType
	DBHost     string
	DBPort     int
	DBName     string
	DBUser     string
	DBPassword string
	DBPath     string // для SQLite
	DBSSLMode  string // sslmode для PostgreSQL: disable/require/verify-full/...

	// Сервер.
	Addr string // например ":8080"

	DemoMode    bool
	DemoBaseURL string

	// Каталоги.
	ConfigDir string   // /config
	ScanPaths []string // каталоги сканирования — пути КАК ВВОДИТ ПОЛЬЗОВАТЕЛЬ
	// (обычно абсолютные пути на хосте, например /srv/.../e-Book)

	// HostLib и RootLib — обе стороны одного bind mount. В UI показывается хостовый путь.
	HostLib string // EOPDS_HOST_LIB — путь библиотеки на хосте
	RootLib string // EOPDS_ROOT_LIB — путь библиотеки внутри контейнера

	// BackupDir — каталог хранения резервных копий книг (EOPDS_BACKUP_DIR).
	// Пусто — <ConfigDir>/bak: он уже смонтирован как постоянный том.
	BackupDir string

	// Самообновление (см. docs/admin/self-update.md).
	// UpdateCheckInterval — период фоновой проверки релизов на GitHub
	// (EOPDS_UPDATE_CHECK_INTERVAL, по умолчанию 6h; 0 — проверки выключены).
	// UpdatePrerelease — учитывать пре-релизы (EOPDS_UPDATE_PRERELEASE).
	// GitHubToken — опциональный PAT (EOPDS_GITHUB_TOKEN): повышает лимит
	// GitHub API и даёт доступ к приватному репозиторию.
	UpdateCheckInterval time.Duration
	UpdatePrerelease    bool
	GitHubToken         string
	TelegramBotToken    string // EOPDS_TELEGRAM_BOT_TOKEN, читается только из ENV

	// LogLevel фильтрует сообщения сервера и сканера до форматирования.
	// При выключенном LogHTTPRequests записываются только ошибки и медленные запросы.
	LogLevel        string
	LogHTTPRequests bool

	// Корневой администратор из конфига (может быть пустым).
	Admin AdminConfig
}

// configFile — структура /config/config.json.
type configFile struct {
	SchemaVersion int          `json:"schema_version,omitempty"`
	Server        serverFile   `json:"server"`
	DB            dbFile       `json:"db"`
	ScanPaths     []string     `json:"scan_paths,omitempty"`
	Log           *logFile     `json:"log,omitempty"`
	Admin         *AdminConfig `json:"admin,omitempty"`
}

type serverFile struct {
	Addr string `json:"addr,omitempty"`
}

// logFile — секция log в config.json (необязательная).
//
// Именно указатель: omitempty на структуре не действует, и при значении по
// умолчанию в файле появлялась бы пустая секция "log": {}.
type logFile struct {
	Level string `json:"level,omitempty"`
	HTTP  *bool  `json:"http,omitempty"`
}

// dbFile — секция db в config.json (и legacy /config/db.json).
type dbFile struct {
	Type     string `json:"type"`
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	Name     string `json:"name,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Path     string `json:"path,omitempty"`
	SSLMode  string `json:"sslmode,omitempty"`
}

// Default — значения по умолчанию (соответствуют контракту развёртывания).
func Default() Config {
	return Config{
		DBType:    DBPostgres,
		DBHost:    "localhost",
		DBPort:    5432,
		DBName:    "eopds",
		Addr:      ":8080",
		ConfigDir: "/config",
		ScanPaths: nil,
		RootLib:   "/books", // контракт развёртывания: библиотека в /books

		// Проверка обновлений включена по умолчанию раз в 6 часов.
		UpdateCheckInterval: DefaultUpdateCheckInterval,
		UpdatePrerelease:    false,

		// Журнал: обычный уровень без построчного лога запросов.
		LogLevel:        DefaultLogLevel,
		LogHTTPRequests: false,
	}
}

const DefaultLogLevel = "info"

// Допустимые значения LogLevel.
const (
	LogLevelError = "error"
	LogLevelWarn  = "warn"
	LogLevelInfo  = "info"
	LogLevelDebug = "debug"
)

func ValidLogLevel(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case LogLevelError, LogLevelWarn, LogLevelInfo, LogLevelDebug:
		return true
	}
	return false
}

// NormalizeLogLevel приводит уровень к нижнему регистру и проверяет его.
// Пустое или некорректное значение превращается в DefaultLogLevel: опечатка
// в ENV не должна ронять сервис.
func NormalizeLogLevel(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if ValidLogLevel(s) {
		return s
	}
	return DefaultLogLevel
}

const DefaultUpdateCheckInterval = 6 * time.Hour

// ConfigPath возвращает путь к единому файлу конфигурации.
func ConfigPath(configDir string) string {
	return filepath.Join(configDir, "config.json")
}

// DBConfigPath возвращает путь к legacy-файлу конфигурации БД.
func DBConfigPath(configDir string) string {
	return filepath.Join(configDir, "db.json")
}

// Configured сообщает, задана ли конфигурация (ENV, config.json или db.json).
// Если не задана — сервис должен показать мастер установки.
func Configured(cfg Config) bool {
	if os.Getenv("EOPDS_DB_TYPE") != "" {
		return true
	}
	if _, err := os.Stat(ConfigPath(cfg.ConfigDir)); err == nil {
		return true
	}
	if _, err := os.Stat(DBConfigPath(cfg.ConfigDir)); err == nil {
		return true
	}
	return false
}

// Load собирает конфигурацию: ENV > config.json > db.json (legacy) > defaults.
func Load() (Config, error) {
	cfg := Default()
	if value := os.Getenv("DEMO_MODE"); value != "" {
		demo, err := strconv.ParseBool(value)
		if err != nil {
			cfg.DemoMode = true
			return cfg, fmt.Errorf("DEMO_MODE: %w", err)
		}
		if demo {
			cfg.DemoMode = true
			cfg.DBType = DBSQLite
			cfg.ConfigDir = strings.TrimSpace(os.Getenv("EOPDS_DEMO_DIR"))
			if !filepath.IsAbs(cfg.ConfigDir) || filepath.Clean(cfg.ConfigDir) == "/" {
				return cfg, fmt.Errorf("DEMO_MODE requires a dedicated absolute EOPDS_DEMO_DIR")
			}
			cfg.DemoBaseURL = strings.TrimSpace(os.Getenv("EOPDS_DEMO_BASE_URL"))
			cfg.UpdateCheckInterval = 0
			if root := os.Getenv("EOPDS_ROOT_LIB"); root != "" {
				cfg.RootLib = root
			}
			if addr := os.Getenv("EOPDS_SERVER_ADDR"); addr != "" {
				cfg.Addr = addr
			}
			return cfg, nil
		}
	}

	// Базовые пути из ENV (влияют на поиск файла конфига).
	if v := os.Getenv("EOPDS_CONFIG_DIR"); v != "" {
		cfg.ConfigDir = v
	}

	// 1) Единый config.json; 2) legacy db.json.
	var loadErr error
	if _, err := os.Stat(ConfigPath(cfg.ConfigDir)); err == nil {
		if err := cfg.applyConfigFile(); err != nil {
			loadErr = err
		}
	} else if _, err := os.Stat(DBConfigPath(cfg.ConfigDir)); err == nil {
		if err := cfg.applyDBFile(); err != nil {
			loadErr = err
		}
	}

	// 3) ENV поверх (совместимость развёртывания).
	if v := os.Getenv("EOPDS_SERVER_ADDR"); v != "" {
		cfg.Addr = v
	}
	// Маппинг «хост → контейнер» для путей библиотеки. HostLib — путь на
	// хосте (как его видит пользователь), RootLib — точка монтирования
	// внутри контейнера (EOPDS_ROOT_LIB, по умолчанию /books).
	if v := os.Getenv("EOPDS_ROOT_LIB"); v != "" {
		cfg.RootLib = v
	}
	if v := os.Getenv("EOPDS_HOST_LIB"); v != "" {
		cfg.HostLib = v
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_BACKUP_DIR")); v != "" {
		cfg.BackupDir = v
	}
	// EOPDS_ROOT_LIB как единственный путь сканирования — только если список
	// ещё пуст И не задан явный хост-корень (иначе пользователь укажет путь сам).
	if v := os.Getenv("EOPDS_ROOT_LIB"); v != "" && len(cfg.ScanPaths) == 0 && cfg.HostLib == "" {
		cfg.ScanPaths = []string{v}
	}
	if os.Getenv("EOPDS_DB_TYPE") != "" {
		cfg.applyEnv()
	}
	// Обновления читаются из ENV всегда (независимо от того, сконфигурирована
	// ли БД): проверка версий не требует хранилища.
	cfg.applyUpdateEnv()
	cfg.TelegramBotToken = strings.TrimSpace(os.Getenv("EOPDS_TELEGRAM_BOT_TOKEN"))
	// Логи тоже читаются всегда: журнал нужен и до подключения к БД
	// (например, чтобы диагностировать саму проблему подключения).
	cfg.applyLogEnv()

	if loadErr != nil {
		return cfg, loadErr
	}
	if !Configured(cfg) {
		// Не сконфигурировано — вернём дефолты; сервис покажет инсталлятор.
		return cfg, nil
	}
	return cfg, cfg.validate()
}

// applyConfigFile читает /config/config.json.
func (c *Config) applyConfigFile() error {
	b, err := os.ReadFile(ConfigPath(c.ConfigDir))
	if err != nil {
		return err
	}
	var f configFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("config: parse config.json: %w", err)
	}
	if f.Server.Addr != "" {
		c.Addr = f.Server.Addr
	}
	c.applyDB(f.DB)
	if len(f.ScanPaths) > 0 {
		c.ScanPaths = append([]string(nil), f.ScanPaths...)
	}
	if f.Log != nil {
		if f.Log.Level != "" {
			c.LogLevel = NormalizeLogLevel(f.Log.Level)
		}
		if f.Log.HTTP != nil {
			c.LogHTTPRequests = *f.Log.HTTP
		}
	}
	if f.Admin != nil {
		c.Admin = *f.Admin
	}
	return nil
}

func (c *Config) applyDB(f dbFile) {
	if t := DBType(strings.ToLower(f.Type)); t != "" {
		c.DBType = t
	}
	if f.Host != "" {
		c.DBHost = f.Host
	}
	if f.Port != 0 {
		c.DBPort = f.Port
	}
	if f.Name != "" {
		c.DBName = f.Name
	}
	if f.User != "" {
		c.DBUser = f.User
	}
	c.DBPassword = f.Password
	c.DBPath = f.Path
	if f.SSLMode != "" {
		c.DBSSLMode = f.SSLMode
	}
}

// applyEnv заполняет поля БД из ENV (приоритетнее файла).
func (c *Config) applyEnv() {
	c.DBType = DBType(strings.ToLower(os.Getenv("EOPDS_DB_TYPE")))
	if v := os.Getenv("EOPDS_DB_HOST"); v != "" {
		c.DBHost = v
	}
	if v := os.Getenv("EOPDS_DB_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			c.DBPort = p
		}
	}
	if v := os.Getenv("EOPDS_DB_NAME"); v != "" {
		c.DBName = v
	}
	if v := os.Getenv("EOPDS_DB_USER"); v != "" {
		c.DBUser = v
	}
	if v := os.Getenv("EOPDS_DB_PASSWORD"); v != "" {
		c.DBPassword = v
	}
	if v := os.Getenv("EOPDS_DB_PATH"); v != "" {
		c.DBPath = v
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_DB_SSLMODE")); v != "" {
		c.DBSSLMode = v
	}
}

// applyUpdateEnv читает ENV самообновления:
//
//	EOPDS_UPDATE_CHECK_INTERVAL — период проверки (duration, например 6h);
//	                              "0" (или 0s) — проверки выключены;
//	EOPDS_UPDATE_PRERELEASE     — учитывать пре-релизы (bool, напр. true/1);
//	EOPDS_GITHUB_TOKEN          — токен GitHub API (опционально).
//
// Некорректные значения игнорируются: сервис продолжает работать со
// значением по умолчанию, чтобы опечатка в ENV не мешала запуску.
func (c *Config) applyUpdateEnv() {
	if v := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_CHECK_INTERVAL")); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= 0 {
			c.UpdateCheckInterval = d
		}
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_UPDATE_PRERELEASE")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.UpdatePrerelease = b
		}
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_GITHUB_TOKEN")); v != "" {
		c.GitHubToken = v
	}
}

func (c Config) UpdatesEnabled() bool { return c.UpdateCheckInterval > 0 }

// applyLogEnv читает ENV логирования:
//
//	EOPDS_LOG_LEVEL — error|warn|info|debug (по умолчанию info);
//	EOPDS_LOG_HTTP  — true/1 — писать строку на каждый HTTP-запрос.
//
// Некорректные значения игнорируются: журнал не должен мешать запуску.
func (c *Config) applyLogEnv() {
	if v := strings.TrimSpace(os.Getenv("EOPDS_LOG_LEVEL")); v != "" {
		c.LogLevel = NormalizeLogLevel(v)
	} else {
		c.LogLevel = NormalizeLogLevel(c.LogLevel)
	}
	if v := strings.TrimSpace(os.Getenv("EOPDS_LOG_HTTP")); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.LogHTTPRequests = b
		}
	}
}

// applyDBFile читает legacy /config/db.json (только БД).
func (c *Config) applyDBFile() error {
	b, err := os.ReadFile(DBConfigPath(c.ConfigDir))
	if err != nil {
		return err
	}
	var f dbFile
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("config: parse db.json: %w", err)
	}
	c.applyDB(f)
	return nil
}

// SaveConfigFile сохраняет единый конфиг в /config/config.json.
func SaveConfigFile(configDir string, cfg Config) error {
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		return fmt.Errorf("config: mkdir %s: %w", configDir, err)
	}
	f := configFile{
		SchemaVersion: 2,
		Server:        serverFile{Addr: cfg.Addr},
		ScanPaths:     cfg.ScanPaths,
		DB: dbFile{
			Type:     string(cfg.DBType),
			Host:     cfg.DBHost,
			Port:     cfg.DBPort,
			Name:     cfg.DBName,
			User:     cfg.DBUser,
			Password: cfg.DBPassword,
			Path:     cfg.DBPath,
			SSLMode:  cfg.DBSSLMode,
		},
	}
	if cfg.Admin.Username != "" {
		a := cfg.Admin
		f.Admin = &a
	}
	// Секцию логирования пишем, только если значения отличаются от
	// умолчаний: иначе файл замусорится полями, которые ничего не меняют.
	lf := logFile{}
	if lvl := NormalizeLogLevel(cfg.LogLevel); lvl != DefaultLogLevel {
		lf.Level = lvl
	}
	if cfg.LogHTTPRequests {
		http := true
		lf.HTTP = &http
	}
	if lf.Level != "" || lf.HTTP != nil {
		f.Log = &lf
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	path := ConfigPath(configDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return fmt.Errorf("config: write %s: %w", tmp, err)
	}
	return os.Rename(tmp, path)
}

func (c Config) validate() error {
	switch c.DBType {
	case DBPostgres:
		if c.DBHost == "" || c.DBName == "" || c.DBUser == "" {
			return fmt.Errorf("config: postgres requires host, name and user")
		}
		if c.DBPort == 0 {
			return fmt.Errorf("config: postgres requires port")
		}
	case DBSQLite:
		if c.DBPath == "" {
			return fmt.Errorf("config: sqlite requires path")
		}
	case "":
		return fmt.Errorf("config: EOPDS_DB_TYPE is empty")
	default:
		return fmt.Errorf("config: unsupported DB type %q", c.DBType)
	}
	return nil
}

// PostgresSSLMode возвращает допустимый sslmode для PostgreSQL. Если
// настройка не задана (или некорректна), для локальной БД выбирается
// disable, а для удалённой — require (TLS без проверки сертификата).
func (c Config) PostgresSSLMode() string {
	mode := strings.ToLower(strings.TrimSpace(c.DBSSLMode))
	switch mode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
		return mode
	}
	host := strings.TrimSpace(c.DBHost)
	if host == "" || strings.EqualFold(host, "localhost") {
		return "disable"
	}
	if strings.HasPrefix(host, "/") {
		return "disable" // unix-сокет
	}
	if h := strings.Trim(host, "[]"); h != "" {
		if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
			return "disable"
		}
	}
	return "require"
}

// PostgresDSN строит DSN для jackc/pgx (URL-формат).
// Логин, пароль и имя БД экранируются через url.URL/url.UserPassword, чтобы
// спецсимволы (@ : / ? # %) не ломали разбор DSN и не подменяли параметры.
func (c Config) PostgresDSN() string {
	u := &url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.DBUser, c.DBPassword),
		Path:   "/" + c.DBName,
	}
	// default_query_exec_mode=exec — pgx отправляет запросы без отдельного
	// Parse-шага; при массовом импорте (миллионы коротких INSERT/SELECT)
	// это заметно снижает накладные расходы. statement_cache_capacity=512
	// покрывает запросы импорта и чтения.
	q := url.Values{}
	if host := strings.TrimSpace(c.DBHost); strings.HasPrefix(host, "/") {
		// Unix-сокет передаётся параметром host, а не частью authority URL.
		q.Set("host", host)
		q.Set("port", strconv.Itoa(c.DBPort))
	} else {
		u.Host = net.JoinHostPort(c.DBHost, strconv.Itoa(c.DBPort))
	}
	q.Set("sslmode", c.PostgresSSLMode())
	q.Set("default_query_exec_mode", "exec")
	q.Set("statement_cache_capacity", "512")
	u.RawQuery = q.Encode()
	return u.String()
}

// SQLiteDSN строит DSN для modernc.org/sqlite (файл).
// WAL и busy_timeout — для конкурентного доступа приложения и установки.
func (c Config) SQLiteDSN() string {
	if c.DBPath == "file::memory:" || strings.HasPrefix(c.DBPath, "file:") {
		return c.DBPath
	}
	return "file:" + c.DBPath + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
}

// ResolveLibraryPath переводит путь, введённый пользователем (обычно
// абсолютный path на хосте), в путь, доступный внутри контейнера.
//
// Правило: если p начинается с HostLib (хост-корень библиотеки), префикс
// HostLib заменяется на RootLib (контейнерный корень, /books). Иначе путь
// возвращается без изменений — это либо уже контейнерный путь, либо когда
// маппинг не задан (HostLib пуст). Пробелы по краям обрезаются.
func (c Config) ResolveLibraryPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	host := strings.TrimRight(c.HostLib, "/")
	if host == "" {
		return p
	}
	root := strings.TrimRight(c.RootLib, "/")
	if root == "" {
		root = "/books"
	}
	// Один и тот же каталог (двоеточие не входит в путь файловой системы).
	if p == host {
		return root
	}
	if strings.HasPrefix(p, host+"/") {
		return root + p[len(host):]
	}
	return p
}

// LibraryRoot возвращает корневой каталог коллекции ВНУТРИ контейнера.
// Используется для чтения файлов книг (обложки и т.п.), где пути в БД
// хранятся относительно этого корня. Берётся первый каталог сканирования,
// отображённый через ResolveLibraryPath.
func (c Config) LibraryRoot() string {
	if len(c.ScanPaths) > 0 && strings.TrimSpace(c.ScanPaths[0]) != "" {
		return c.ResolveLibraryPath(c.ScanPaths[0])
	}
	if c.RootLib != "" {
		return c.RootLib
	}
	return "/books"
}

// BackupStorage — каталог хранения резервных копий книг: значение
// EOPDS_BACKUP_DIR, а если оно не задано — <ConfigDir>/bak.
func (c Config) BackupStorage() string {
	if dir := strings.TrimSpace(c.BackupDir); dir != "" {
		return dir
	}
	return filepath.Join(c.ConfigDir, "bak")
}
