// Package api предоставляет HTTP- и WebSocket-интерфейс Transit Lab поверх
// бизнес-ядра ports.Engine: приём телематики, списки, карточки и ревизии
// вердиктов рейсов, live-положение ТС и поток изменений. Доступ проверяется
// по ключу в заголовке X-API-Key с ролями viewer, dispatcher и ingest; всё,
// что не разрешено роли явно, запрещено. Пакет зависит только от контрактов
// ports и общих типов domain, а не от конкретной реализации ядра.
package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"transitlab/internal/ports"
)

// Role - роль ключа доступа.
type Role string

// Роли ключей доступа: viewer читает рейсы, ТС, потери связи и поток
// изменений; dispatcher дополнительно загружает телематику, завершает
// рейсы по плановому времени и читает очередь разбора наблюдений; ingest
// только передаёт телематику.
const (
	RoleViewer     Role = "viewer"
	RoleDispatcher Role = "dispatcher"
	RoleIngest     Role = "ingest"
)

// MinKeyLength - минимальная длина значения ключа доступа в символах; более
// короткие ключи не дают доступа.
const MinKeyLength = 16

// Значения настроек по умолчанию: размер тела запроса в байтах, число
// записей в одной пачке телематики, размер одной записи в байтах (точка
// GPS занимает меньше 1 КиБ; предел держит запись далеко ниже предела
// сообщения брокера), срок обработки обычного запроса, срок
// записи, период ping и период сверки с ядром для WebSocket, размер очереди
// одного подписчика, глубина журнала уведомлений для продолжения по курсору
// и размеры страниц.
const (
	DefaultMaxBodyBytes        int64 = 16 << 20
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
)

// Key - описание ключа доступа: роль, арендатор и источник телематики.
// TenantID задаёт арендатора всех данных, принимаемых и читаемых по ключу.
// Непустой SourceID закрепляет ключ за источником: source_id запроса с
// другим значением отклоняется.
type Key struct {
	Role     Role   `json:"role" yaml:"role"`
	TenantID string `json:"tenant_id" yaml:"tenant_id"`
	SourceID string `json:"source_id,omitempty" yaml:"source_id,omitempty"`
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
// WSOriginPatterns - разрешённые Origin для браузерных подключений
// WebSocket помимо собственного хоста. Нулевые значения числовых полей
// заменяются значениями по умолчанию.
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
	DefaultPageSize     int
	MaxPageSize         int
	Now                 func() time.Time
	Ready               func(ctx context.Context) error
	BaseContext         context.Context
	Logger              *slog.Logger
}

// Validate проверяет настройки: каждый ключ не короче MinKeyLength, имеет
// известную роль и непустого арендатора; числовые лимиты неотрицательны;
// размер страницы по умолчанию не больше предельного. Возвращает
// объединённую ошибку по всем нарушениям без значений ключей. New
// пропускает некорректные ключи, поэтому Validate следует вызывать при
// запуске сервиса.
func (o Options) Validate() error {
	var errs []error
	for value, k := range o.Keys {
		if err := checkKey(value, k); err != nil {
			errs = append(errs, err)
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
// ключа: в сообщение попадают только роль и арендатор.
func checkKey(value string, k Key) error {
	switch {
	case len(value) < MinKeyLength:
		return fmt.Errorf("api: key for tenant %q role %q is shorter than %d characters", k.TenantID, k.Role, MinKeyLength)
	case k.Role != RoleViewer && k.Role != RoleDispatcher && k.Role != RoleIngest:
		return fmt.Errorf("api: key for tenant %q has unknown role %q", k.TenantID, k.Role)
	case k.TenantID == "":
		return fmt.Errorf("api: key with role %q has empty tenant", k.Role)
	case k.SourceID != "" && !validID(k.SourceID):
		return fmt.Errorf("api: key for tenant %q role %q has invalid source_id", k.TenantID, k.Role)
	}
	return nil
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

// server - состояние обработчика API: ядро, настройки, ключи по SHA-256
// значения и концентратор уведомлений для WebSocket.
type server struct {
	engine ports.Engine
	opts   Options
	keys   map[[sha256.Size]byte]Key
	hub    *hub
	log    *slog.Logger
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
// индексирует корректные ключи по SHA-256 значения и создаёт концентратор
// уведомлений.
func newServer(engine ports.Engine, opts Options) *server {
	o := opts.withDefaults()
	s := &server{
		engine: engine,
		opts:   o,
		keys:   make(map[[sha256.Size]byte]Key, len(o.Keys)),
		log:    o.Logger,
	}
	for value, k := range o.Keys {
		if err := checkKey(value, k); err != nil {
			s.log.Warn("api: key ignored", "error", err)
			continue
		}
		s.keys[sha256.Sum256([]byte(value))] = k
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

// routes собирает маршрутизатор: проверки здоровья без ключа, группу
// /api/v1 с аутентификацией, сроком обработки и проверкой роли на каждом
// маршруте, отдельный маршрут WebSocket без срока обработки.
func (s *server) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(s.recoverer)
	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, CodeNotFound, "route not found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusMethodNotAllowed, CodeMethodNotAllowed, "method not allowed")
	})
	r.Get("/healthz", s.handleHealthz)
	r.Get("/readyz", s.handleReadyz)
	r.Route("/api/v1", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(s.authenticate(false), s.timeout)
			r.With(s.require(permIngest)).Post("/telemetry", s.handleIngest)
			r.With(s.require(permRead)).Get("/trips", s.handleTrips)
			r.With(s.require(permRead)).Get("/trips/{tripID}", s.handleTrip)
			r.With(s.require(permRead)).Get("/trips/{tripID}/revisions", s.handleRevisions)
			r.With(s.require(permAdvance)).Post("/lifecycle/advance", s.handleAdvance)
			r.With(s.require(permRead)).Get("/vehicles", s.handleVehicles)
			r.With(s.require(permRead)).Get("/vehicles/{deviceID}/live", s.handleLive)
			r.With(s.require(permRead)).Get("/vehicles/{deviceID}/outages", s.handleOutages)
			r.With(s.require(permReview)).Get("/review", s.handleReview)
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
			s.log.Error("api: handler panic", "panic", v, "path", r.URL.Path)
			writeError(w, http.StatusInternalServerError, CodeInternal, "internal error")
		}()
		next.ServeHTTP(w, r)
	})
}
