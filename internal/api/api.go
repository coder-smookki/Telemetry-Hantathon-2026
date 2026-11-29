// Package api предоставляет HTTP- и WebSocket-интерфейс Transit Lab поверх
// бизнес-ядра ports.Engine: приём телематики, списки, карточки и ревизии
// вердиктов рейсов, live-положение ТС и поток изменений, а также
// возможности волны 5, которые ядро реализует отдельными интерфейсами
// ports (карта доказательств, наряд, пересчёт по окнам, переоценка,
// оповещения): API проверяет их приведением типа и отвечает 409
// NOT_SUPPORTED, если ядро возможность не даёт. Доступ проверяется по
// ключу в заголовке X-API-Key с ролями dispatcher, manager (прежнее имя
// viewer), engineer и ingest; всё, что не разрешено роли явно, запрещено.
// Пакет зависит только от контрактов ports и общих типов domain, а не от
// конкретной реализации ядра.
package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"transitlab/internal/ports"
)

// Role - роль ключа доступа.
type Role string

// Роли ключей доступа (матрица разрешений - rolePermissions): dispatcher -
// диспетчер (он же контролёр): чтение, ручное решение по рейсу, зоны помех,
// завершение рейсов по плановому времени, пересчёт одного рейса в окне
// пересчёта, назначение ТС, оповещения, журнал аудита; manager -
// руководитель транспортного предприятия и представитель администрации:
// только сводка и рейсы, без вмешательства; engineer - инженер данных (он же
// администратор): чтение, загрузка поздней истории через приём, пересчёт
// рейса и интервала, переоценка окончательных вердиктов, назначение ТС и
// привязка устройств, оповещения, очередь разбора, журнал аудита; ingest -
// источник телематики: только приём данных своего источника. viewer -
// прежнее имя роли manager, оставлено для совместимости ключей.
const (
	RoleDispatcher Role = "dispatcher"
	RoleManager    Role = "manager"
	RoleEngineer   Role = "engineer"
	RoleIngest     Role = "ingest"
	RoleViewer     Role = "viewer"
)

// MinKeyLength - минимальная длина значения ключа доступа в символах; более
// короткие ключи не дают доступа. Для хешированной записи (HashedKeyPrefix)
// длину значения проверить нельзя: такие ключи создаются генератором
// случайных значений (см. SECURITY.md).
const MinKeyLength = 16

// AnyDevice - запись списка devices ключа, разрешающая данные любого
// устройства арендатора (явный отказ от закрепления устройств).
const AnyDevice = "*"

// Значения настроек по умолчанию: размер тела запроса в байтах, число
// записей в одной пачке телематики, размер одной записи в байтах (точка
// ГЛОНАСС/GPS занимает меньше 1 КиБ; предел держит запись далеко ниже предела
// сообщения брокера), срок обработки обычного запроса, срок
// записи, период ping и период сверки с ядром для WebSocket, размер очереди
// одного подписчика, глубина журнала уведомлений для продолжения по курсору,
// размеры страниц, частота запросов одного ключа (в секунду) и наибольший
// всплеск запросов ключа.
const (
	DefaultMaxBodyBytes        int64 = 4 << 20
	DefaultMaxRecords                = 100_000
	DefaultMaxRecordBytes            = 64 << 10
	DefaultRequestTimeout            = 30 * time.Second
	DefaultWSWriteTimeout            = 10 * time.Second
	DefaultWSPingInterval            = 30 * time.Second
	DefaultWSReconcileInterval       = 30 * time.Second
	DefaultWSQueueSize               = 1024
	DefaultWSReplaySize              = 65_536
	DefaultPageSize                  = 100
	DefaultMaxPageSize               = 1000
	DefaultRateLimit                 = 100.0
	DefaultRateBurst                 = 200
)

// Key - описание ключа доступа: роль, арендатор, источник телематики,
// устройства источника и имя. TenantID задаёт арендатора всех данных,
// принимаемых и читаемых по ключу. Непустой SourceID закрепляет ключ за
// источником: source_id запроса с другим значением отклоняется; ключ роли
// ingest обязан быть закреплён за источником. Devices - устройства,
// зарегистрированные за источником ключа: точный идентификатор, начало
// идентификатора со звёздочкой в конце ("SYN-V*") или AnyDevice ("*" -
// любое устройство арендатора). Ключ со списком принимает только записи
// этих устройств, запись другого устройства отклоняет всю пачку (403
// DEVICE_FORBIDDEN); ключ роли ingest обязан иметь непустой список, поэтому
// источник не может подменить данные устройства другого источника того же
// арендатора. Name - имя владельца ключа в журнале аудита и ручных
// решениях (пусто - роль и отпечаток значения ключа).
type Key struct {
	Role     Role     `json:"role" yaml:"role"`
	TenantID string   `json:"tenant_id" yaml:"tenant_id"`
	SourceID string   `json:"source_id,omitempty" yaml:"source_id,omitempty"`
	Devices  []string `json:"devices,omitempty" yaml:"devices,omitempty"`
	Name     string   `json:"name,omitempty" yaml:"name,omitempty"`
}

// Options - настройки API.
//
// Keys сопоставляет значение ключа доступа и его описание. MaxBodyBytes -
// предельный размер тела запроса в байтах (превышение - 413). MaxRecords -
// предельное число записей телематики в одном запросе. MaxRecordBytes -
// предельный размер одной записи (элемента JSON, строки NDJSON, строки CSV)
// в байтах: больше - 413 RECORD_TOO_LARGE с номером записи до вызова ядра,
// поэтому одна огромная запись не делает всю пачку неприёмной навсегда.
// RequestTimeout -
// срок обработки обычного запроса, включая чтение тела. WSWriteTimeout -
// срок записи одного сообщения WebSocket, WSPingInterval - период проверки
// живости соединения. WSReconcileInterval - период сверки отправленного
// соединению состояния с ядром: ядро может не доставить уведомление
// медленному подписчику, и сверка досылает более новые положения и
// ревизии. WSQueueSize - очередь уведомлений одного подписчика;
// при переполнении подписчик получает новый снимок. WSReplaySize - число
// последних уведомлений, по которым возможно продолжение по курсору.
// DefaultPageSize и MaxPageSize - размер страницы списка рейсов по
// умолчанию и предельный. Now - часы для времени приёма; nil - time.Now.
// Ready - проверка готовности для /readyz; nil - сервис готов. BaseContext
// ограничивает жизнь подписки на уведомления ядра и соединений WebSocket;
// nil - context.Background. Logger - журнал ошибок; nil - slog.Default.
// AllowedOrigins - шаблоны хостов (path.Match по хосту из заголовка
// Origin, например "dispatch.example.ru" или "*.example.ru") других
// адресов, с которых браузеру разрешены запросы к API (CORS) и
// подключения WebSocket; пусто - только собственный адрес сервиса.
// WSOriginPatterns - прежнее имя того же списка, значения объединяются.
// RateLimit - допустимая частота запросов одного ключа в секунду (0 -
// DefaultRateLimit, отрицательное - без ограничения), RateBurst -
// наибольший всплеск запросов ключа (0 - DefaultRateBurst); превышение -
// 429 RATE_LIMITED с Retry-After. Пачка телематики дополнительно расходует
// маркер за каждые полные 64 КиБ тела. MaxIngestPerKey и MaxIngest -
// наибольшее число пачек телематики в обработке на один ключ и на весь
// сервис (сверх них - 429 RATE_LIMITED и 503 INGEST_UNAVAILABLE с
// Retry-After до чтения тела); WSMaxPerKey, WSMaxPerTenant и WSMax -
// наибольшее число открытых потоков WebSocket на ключ, на арендатора и на
// весь сервис (сверх них - 429 RATE_LIMITED и 503 STREAM_UNAVAILABLE до
// установления соединения). Нулевые значения числовых полей заменяются
// значениями по умолчанию.
type Options struct {
	Keys                map[string]Key
	MaxBodyBytes        int64
	MaxRecords          int
	MaxRecordBytes      int
	RequestTimeout      time.Duration
	WSWriteTimeout      time.Duration
	WSPingInterval      time.Duration
	WSReconcileInterval time.Duration
	WSQueueSize         int
	WSReplaySize        int
	WSOriginPatterns    []string
	AllowedOrigins      []string
	RateLimit           float64
	RateBurst           int
	MaxIngestPerKey     int
	MaxIngest           int
	WSMaxPerKey         int
	WSMaxPerTenant      int
	WSMax               int
	DefaultPageSize     int
	MaxPageSize         int
	Now                 func() time.Time
	Ready               func(ctx context.Context) error
	BaseContext         context.Context
	Logger              *slog.Logger
}

// Validate проверяет настройки: каждый ключ не короче MinKeyLength (или
// корректная хешированная запись HashedKeyPrefix), имеет известную роль и
// непустого арендатора, ключ ingest закреплён за источником и его
// устройствами; один ключ не записан дважды (обычной и хешированной
// записью); имена ключей одного арендатора различны и не похожи на
// имена, которые сервис даёт ключам без имени (роль и отпечаток: по имени
// журнал аудита и ручные решения отличают людей); числовые лимиты
// неотрицательны; размер страницы по умолчанию не больше предельного;
// шаблоны Origin разбираются. Возвращает объединённую ошибку по всем
// нарушениям без значений ключей. New пропускает некорректные ключи и
// ключи с повторяющимся именем, поэтому Validate следует вызывать при
// запуске сервиса.
func (o Options) Validate() error {
	var errs []error
	seen := map[[sha256.Size]byte]bool{}
	for value, k := range o.Keys {
		if err := checkKey(value, k); err != nil {
			errs = append(errs, err)
			continue
		}
		d, _, _ := configDigest(value)
		if seen[d] {
			errs = append(errs, fmt.Errorf("api: key for tenant %q role %q is listed twice (plain and hashed)", k.TenantID, k.Role))
		}
		seen[d] = true
	}
	for _, dup := range duplicateNames(o.Keys) {
		errs = append(errs, fmt.Errorf("api: several keys of tenant %q are named %q; names identify people in the audit log", dup[0], dup[1]))
	}
	for _, pat := range append(slices.Clone(o.AllowedOrigins), o.WSOriginPatterns...) {
		if _, err := path.Match(pat, ""); err != nil || pat == "" {
			errs = append(errs, fmt.Errorf("api: allowed origin pattern %q is invalid", pat))
		}
	}
	limits := []struct {
		name  string
		value int64
	}{
		{"MaxBodyBytes", o.MaxBodyBytes},
		{"MaxRecords", int64(o.MaxRecords)},
		{"MaxRecordBytes", int64(o.MaxRecordBytes)},
		{"RequestTimeout", int64(o.RequestTimeout)},
		{"WSWriteTimeout", int64(o.WSWriteTimeout)},
		{"WSPingInterval", int64(o.WSPingInterval)},
		{"WSReconcileInterval", int64(o.WSReconcileInterval)},
		{"WSQueueSize", int64(o.WSQueueSize)},
		{"WSReplaySize", int64(o.WSReplaySize)},
		{"DefaultPageSize", int64(o.DefaultPageSize)},
		{"MaxPageSize", int64(o.MaxPageSize)},
		{"RateBurst", int64(o.RateBurst)},
		{"MaxIngestPerKey", int64(o.MaxIngestPerKey)},
		{"MaxIngest", int64(o.MaxIngest)},
		{"WSMaxPerKey", int64(o.WSMaxPerKey)},
		{"WSMaxPerTenant", int64(o.WSMaxPerTenant)},
		{"WSMax", int64(o.WSMax)},
	}
	for _, l := range limits {
		if l.value < 0 {
			errs = append(errs, fmt.Errorf("api: %s must not be negative", l.name))
		}
	}
	if o.DefaultPageSize > 0 && o.MaxPageSize > 0 && o.DefaultPageSize > o.MaxPageSize {
		errs = append(errs, errors.New("api: DefaultPageSize must not exceed MaxPageSize"))
	}
	return errors.Join(errs...)
}

// checkKey проверяет один ключ доступа и возвращает ошибку без значения
// ключа: в сообщение попадают только роль и арендатор. Ключ роли ingest
// без source_id или без списка devices недопустим: источник передаёт
// данные только своего источника и только зарегистрированных за ним
// устройств.
func checkKey(value string, k Key) error {
	_, hashed, derr := configDigest(value)
	switch {
	case derr != nil:
		return fmt.Errorf("api: key for tenant %q role %q: %v", k.TenantID, k.Role, derr)
	case !hashed && len(value) < MinKeyLength:
		return fmt.Errorf("api: key for tenant %q role %q is shorter than %d characters", k.TenantID, k.Role, MinKeyLength)
	case rolePermissions[k.Role.canonical()] == nil:
		return fmt.Errorf("api: key for tenant %q has unknown role %q", k.TenantID, k.Role)
	case k.TenantID == "":
		return fmt.Errorf("api: key with role %q has empty tenant", k.Role)
	case k.SourceID != "" && !validID(k.SourceID):
		return fmt.Errorf("api: key for tenant %q role %q has invalid source_id", k.TenantID, k.Role)
	case k.Role == RoleIngest && k.SourceID == "":
		return fmt.Errorf("api: ingest key for tenant %q must be bound to a source_id", k.TenantID)
	case k.Role == RoleIngest && len(k.Devices) == 0:
		return fmt.Errorf("api: ingest key for tenant %q source %q must list the devices registered to its source (devices; [\"*\"] allows every device of the tenant)", k.TenantID, k.SourceID)
	case k.Name != "" && !validID(k.Name):
		return fmt.Errorf("api: key for tenant %q role %q has invalid name", k.TenantID, k.Role)
	case generatedName.MatchString(k.Name):
		return fmt.Errorf("api: key for tenant %q role %q has a name of the form role-<8 hex digits>, reserved for keys without a name", k.TenantID, k.Role)
	}
	for _, d := range k.Devices {
		if !validDevicePattern(d) {
			return fmt.Errorf("api: key for tenant %q role %q has an invalid devices entry (1-128 bytes without control characters, '*' only at the end)", k.TenantID, k.Role)
		}
	}
	return nil
}

// generatedName - вид имени, которое сервис даёт ключу без имени (роль и
// первые 8 знаков SHA-256 значения): такое имя в файле ключей недопустимо,
// чтобы ключ с явным именем нельзя было спутать с другим ключом.
var generatedName = regexp.MustCompile(`^(dispatcher|manager|engineer|ingest|viewer)-[0-9a-f]{8}$`)

// duplicateNames возвращает пары (арендатор, имя), которые носят несколько
// корректных ключей keys, по возрастанию.
func duplicateNames(keys map[string]Key) [][2]string {
	count := map[[2]string]int{}
	for value, k := range keys {
		if checkKey(value, k) != nil || k.Name == "" {
			continue
		}
		count[[2]string{k.TenantID, k.Name}]++
	}
	var out [][2]string
	for p, n := range count {
		if n > 1 {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(a, b [2]string) int { return strings.Compare(a[0]+"\x00"+a[1], b[0]+"\x00"+b[1]) })
	return out
}

// validDevicePattern сообщает, допустима ли запись списка devices: AnyDevice
// или идентификатор устройства от 1 до 128 байт UTF-8 без управляющих
// символов и пробелов по краям, в котором звёздочка допустима только
// последним символом (начало идентификатора).
func validDevicePattern(p string) bool {
	if p == AnyDevice {
		return true
	}
	body := strings.TrimSuffix(p, "*")
	if body == "" || len(body) > 128 || !utf8.ValidString(body) || strings.TrimSpace(body) != body || strings.Contains(body, "*") {
		return false
	}
	for _, c := range body {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

// allowsDevice сообщает, разрешено ли ключу передавать данные устройства
// device: ключ без списка devices не ограничен устройствами; запись
// AnyDevice разрешает любое устройство, запись со звёздочкой в конце -
// устройства с этим началом идентификатора, остальные записи - точное
// совпадение.
func (k Key) allowsDevice(device string) bool {
	if len(k.Devices) == 0 {
		return true
	}
	for _, p := range k.Devices {
		switch {
		case p == AnyDevice:
			return true
		case strings.HasSuffix(p, "*") && strings.HasPrefix(device, strings.TrimSuffix(p, "*")):
			return true
		case p == device:
			return true
		}
	}
	return false
}

// withDefaults возвращает копию настроек, в которой нулевые и некорректные
// значения заменены значениями по умолчанию.
func (o Options) withDefaults() Options {
	if o.MaxBodyBytes <= 0 {
		o.MaxBodyBytes = DefaultMaxBodyBytes
	}
	if o.MaxRecords <= 0 {
		o.MaxRecords = DefaultMaxRecords
	}
	if o.MaxRecordBytes <= 0 {
		o.MaxRecordBytes = DefaultMaxRecordBytes
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = DefaultRequestTimeout
	}
	if o.WSWriteTimeout <= 0 {
		o.WSWriteTimeout = DefaultWSWriteTimeout
	}
	if o.WSPingInterval <= 0 {
		o.WSPingInterval = DefaultWSPingInterval
	}
	if o.WSReconcileInterval <= 0 {
		o.WSReconcileInterval = DefaultWSReconcileInterval
	}
	if o.WSQueueSize <= 0 {
		o.WSQueueSize = DefaultWSQueueSize
	}
	if o.WSReplaySize <= 0 {
		o.WSReplaySize = DefaultWSReplaySize
	}
	if o.MaxPageSize <= 0 {
		o.MaxPageSize = DefaultMaxPageSize
	}
	if o.DefaultPageSize <= 0 {
		o.DefaultPageSize = DefaultPageSize
	}
	if o.DefaultPageSize > o.MaxPageSize {
		o.DefaultPageSize = o.MaxPageSize
	}
	if o.RateLimit == 0 {
		o.RateLimit = DefaultRateLimit
	}
	if o.RateBurst <= 0 {
		o.RateBurst = DefaultRateBurst
	}
	if o.MaxIngestPerKey <= 0 {
		o.MaxIngestPerKey = DefaultMaxIngestPerKey
	}
	if o.MaxIngest <= 0 {
		o.MaxIngest = DefaultMaxIngest
	}
	if o.WSMaxPerKey <= 0 {
		o.WSMaxPerKey = DefaultWSMaxPerKey
	}
	if o.WSMaxPerTenant <= 0 {
		o.WSMaxPerTenant = DefaultWSMaxPerTenant
	}
	if o.WSMax <= 0 {
		o.WSMax = DefaultWSMax
	}
	o.AllowedOrigins = append(slices.Clone(o.AllowedOrigins), o.WSOriginPatterns...)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.BaseContext == nil {
		o.BaseContext = context.Background()
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return o
}

// server - состояние обработчика API: ядро, настройки, ключи (SHA-256
// значения и описание), ограничители частоты запросов ключей и отказов
// аутентификации, счётчики пачек телематики в обработке и открытых потоков
// WebSocket, отметки последних записей аудита об отказах в доступе,
// концентратор уведомлений для WebSocket и ответы на запросы с заголовком
// Idempotency-Key.
type server struct {
	engine   ports.Engine
	opts     Options
	keys     []storedKey
	limits   *rateLimiter
	failures *rateLimiter
	ingests  *slots
	streams  *slots
	denials  *denialLog
	hub      *hub
	idem     *idempotencyStore
	log      *slog.Logger
}

// New возвращает HTTP-обработчик API поверх engine с настройками opts.
// Маршруты: /healthz, /readyz и группа /api/v1, описанная в
// api/openapi.yaml. Ключи, не прошедшие проверку Options.Validate,
// пропускаются с предупреждением в журнале и не дают доступа. Подписка на
// engine.Subscribe создаётся при первом подключении WebSocket и живёт до
// отмены Options.BaseContext или закрытия канала ядром.
func New(engine ports.Engine, opts Options) http.Handler {
	return newServer(engine, opts).routes()
}

// newServer создаёт состояние обработчика: применяет значения по умолчанию,
// сохраняет корректные ключи по SHA-256 значения (повтор того же ключа
// пропускается), создаёт ограничители частоты по настенным часам (Options.Now
// задаёт только время приёма телематики) и концентратор уведомлений.
func newServer(engine ports.Engine, opts Options) *server {
	o := opts.withDefaults()
	s := &server{
		engine:   engine,
		opts:     o,
		limits:   newRateLimiter(o.RateLimit, float64(o.RateBurst), time.Now),
		failures: newRateLimiter(authFailureRate, authFailureBurst, time.Now),
		ingests:  newSlots(o.MaxIngestPerKey, 0, o.MaxIngest),
		streams:  newSlots(o.WSMaxPerKey, o.WSMaxPerTenant, o.WSMax),
		denials:  newDenialLog(time.Now),
		idem:     newIdempotencyStore(time.Now),
		log:      o.Logger,
	}
	shared := map[[2]string]bool{}
	for _, dup := range duplicateNames(o.Keys) {
		shared[dup] = true
		s.log.Warn("api: keys with a shared name ignored", "tenant", dup[0], "name", dup[1])
	}
	seen := map[[sha256.Size]byte]bool{}
	for value, k := range o.Keys {
		if err := checkKey(value, k); err != nil {
			s.log.Warn("api: key ignored", "error", err)
			continue
		}
		if shared[[2]string{k.TenantID, k.Name}] {
			continue
		}
		d, _, _ := configDigest(value)
		if seen[d] {
			s.log.Warn("api: duplicate key ignored", "tenant", k.TenantID, "role", k.Role)
			continue
		}
		seen[d] = true
		k.Name = keyName(d, k)
		k.Devices = slices.Clone(k.Devices)
		s.keys = append(s.keys, storedKey{digest: d, key: k})
	}
	s.hub = newHub(o.BaseContext, engine, o.Now, o.WSReplaySize, o.WSQueueSize, o.Logger)
	return s
}

// NewServer возвращает http.Server для обработчика h на адресе addr с
// ограничением времени чтения заголовков, простоя и размера заголовков.
// ReadTimeout и WriteTimeout не задаются, потому что соединения WebSocket
// долгоживущие; сроки обычных запросов ограничивает обработчик через
// Options.RequestTimeout. Без прокси addr должен указывать на 127.0.0.1.
func NewServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// routes собирает маршрутизатор: заголовки безопасности и проверку Origin
// (CORS) на каждом ответе, проверки здоровья без ключа, группу /api/v1 с
// аутентификацией, ограничением частоты, сроком обработки и проверкой роли
// на каждом маршруте, отдельный маршрут WebSocket без срока обработки,
// а также контракт /api/openapi.yaml и страницу Swagger UI /api/docs/ без
// ключа (docs.go).
// Маршруты волны 5: карта доказательств (вариант маршрута и трек рейса),
// наряд (назначения ТС, привязки устройств, предложения по совпадению
// трека), переоценка окончательных вердиктов и оповещения.
func (s *server) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer, securityHeaders, s.cors)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, CodeNotFound, "такого адреса в API нет")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "метод не поддерживается для этого адреса")
	})
	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	r.Get("/api/openapi.yaml", s.handleOpenAPI)
	r.Get("/api/docs", s.handleDocsRedirect)
	r.Get("/api/docs/*", s.handleDocs)
	r.Route("/api/v1", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(s.authenticate(false), s.timeout)
			r.With(s.require(permIngest)).Post("/telemetry", s.handleIngest)
			r.With(s.require(permRead)).Get("/trips", s.handleTrips)
			r.With(s.require(permRead)).Get("/trips/{tripID}", s.handleTrip)
			r.With(s.require(permRead)).Get("/trips/{tripID}/revisions", s.handleRevisions)
			r.With(s.require(permRead)).Get("/trips/{tripID}/track", s.handleTrack)
			r.With(s.require(permRead)).Get("/patterns/{patternID}", s.handlePattern)
			r.With(s.require(permAdvance)).Post("/lifecycle/advance", s.handleAdvance)
			r.With(s.require(permRead)).Get("/vehicles", s.handleVehicles)
			r.With(s.require(permRead)).Get("/vehicles/{deviceID}/live", s.handleLive)
			r.With(s.require(permRead)).Get("/vehicles/{deviceID}/outages", s.handleOutages)
			r.With(s.require(permReview)).Get("/review", s.handleReview)
			r.With(s.require(permDecide)).Post("/trips/{tripID}/decision", s.handleDecide)
			r.With(s.require(permDecide)).Delete("/trips/{tripID}/decision", s.handleRevoke)
			r.With(s.require(permRecompute)).Post("/trips/{tripID}/recompute", s.handleRecomputeTrip)
			r.With(s.require(permRecomputeRange)).Post("/recompute", s.handleRecomputeRange)
			r.With(s.require(permReevaluate)).Post("/re-evaluations", s.handleReEvaluate)
			r.With(s.require(permRead)).Get("/assignments", s.handleAssignments)
			r.With(s.require(permAssign)).Post("/assignments", s.handleAssign)
			r.With(s.require(permBind)).Post("/assignments/bindings", s.handleBind)
			r.With(s.require(permAssign)).Get("/assignments/suggestions", s.handleSuggestions)
			r.With(s.require(permAlerts)).Get("/alerts", s.handleAlerts)
			r.With(s.require(permAlerts)).Post("/alerts/{alertID}/ack", s.handleAckAlert)
			r.With(s.require(permSummary)).Get("/summary", s.handleSummary)
			r.With(s.require(permZones)).Get("/zones", s.handleZones)
			r.With(s.require(permZones)).Post("/zones", s.handleAddZone)
			r.With(s.require(permZones)).Delete("/zones/{zoneID}", s.handleRemoveZone)
			r.With(s.require(permAudit)).Get("/audit", s.handleAudit)
			r.With(s.require(permSelf)).Get("/me", s.handleMe)
		})
		r.With(s.authenticate(true), s.require(permRead)).Get("/ws", s.handleWS)
	})
	return r
}

// timeout ограничивает обработку запроса сроком Options.RequestTimeout:
// контекст запроса получает срок, а соединение - сроки чтения тела и записи
// ответа, если транспорт их поддерживает.
func (s *server) timeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), s.opts.RequestTimeout)
		defer cancel()
		rc := http.NewResponseController(w)
		_ = rc.SetReadDeadline(time.Now().Add(s.opts.RequestTimeout))
		_ = rc.SetWriteDeadline(time.Now().Add(s.opts.RequestTimeout + time.Second))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// recoverer перехватывает панику обработчика, пишет её в журнал и отвечает
// 500 с кодом INTERNAL; http.ErrAbortHandler пробрасывается дальше.
func (s *server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			s.log.Error("api: handler panic", "panic", v, "path", r.URL.EscapedPath())
			writeError(w, http.StatusInternalServerError, CodeInternal, "внутренняя ошибка сервера")
		}()
		next.ServeHTTP(w, r)
	})
}
