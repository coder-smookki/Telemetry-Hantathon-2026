package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"transitlab/internal/ports"
)

// Пределы ответов на запросы без действующего ключа: authFailureRate -
// допустимая частота таких ответов в секунду на весь сервис,
// authFailureBurst - наибольший всплеск. Сверх них сервис отвечает 429 без
// записи в журнал, поэтому перебор ключей не забивает журнал и не
// замедляет обработку действующих ключей.
const (
	authFailureRate  = 20.0
	authFailureBurst = 100.0
)

// denialEvery - наименьший промежуток между записями журнала аудита об
// отказе в доступе для одной пары «ключ - причина»: повторные отказы в
// пределах промежутка не записываются, поэтому ключ не может раздуть
// журнал аудита запросами к запрещённым маршрутам.
const denialEvery = 10 * time.Second

// maxAuditDetail - наибольшая длина описания отказа в записи аудита.
const maxAuditDetail = 256

// apiCSP - политика безопасности содержимого ответов API: ответы - только
// данные JSON, поэтому браузеру запрещено исполнять или встраивать их как
// страницу.
const apiCSP = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

// rateLimiter - ограничитель частоты по маркерному ведру на каждый
// идентификатор: rate маркеров в секунду, не больше burst в ведре.
// Отрицательная частота выключает ограничение. Число вёдер ограничено
// числом идентификаторов, которые передаёт вызывающий (ключи доступа из
// настроек или один общий идентификатор).
type rateLimiter struct {
	rate  float64
	burst float64
	now   func() time.Time

	mu      sync.Mutex
	buckets map[[sha256.Size]byte]*bucket
}

// bucket - маркерное ведро: число маркеров и момент последнего пополнения.
type bucket struct {
	tokens float64
	last   time.Time
}

// newRateLimiter создаёт ограничитель с частотой rate маркеров в секунду,
// всплеском burst и часами now.
func newRateLimiter(rate, burst float64, now func() time.Time) *rateLimiter {
	return &rateLimiter{rate: rate, burst: burst, now: now, buckets: map[[sha256.Size]byte]*bucket{}}
}

// allow забирает маркер ведра id и возвращает 0, если запрос разрешён, иначе
// - время до появления маркера (не меньше секунды).
func (l *rateLimiter) allow(id [sha256.Size]byte) time.Duration {
	if l.rate < 0 {
		return 0
	}
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[id]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[id] = b
	}
	if elapsed := now.Sub(b.last).Seconds(); elapsed > 0 {
		b.tokens = math.Min(l.burst, b.tokens+elapsed*l.rate)
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	if l.rate == 0 {
		return time.Hour
	}
	wait := time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
	return max(wait, time.Second)
}

// charge списывает с ведра id ещё tokens маркеров сверх уже взятого
// запросом: ведро может уйти в минус, и следующие запросы ключа ждут его
// пополнения. Отрицательная частота выключает списание.
func (l *rateLimiter) charge(id [sha256.Size]byte, tokens float64) {
	if l.rate < 0 || tokens <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if b, ok := l.buckets[id]; ok {
		b.tokens = math.Max(b.tokens-tokens, -l.burst)
	}
}

// writeRateLimited отвечает 429 RATE_LIMITED с заголовком Retry-After в
// целых секундах (округление вверх).
func writeRateLimited(w http.ResponseWriter, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
	writeError(w, http.StatusTooManyRequests, CodeRateLimited, "слишком много запросов, повторите позже")
}

// failureID - идентификатор общего ведра ответов на запросы без
// действующего ключа.
var failureID = sha256.Sum256([]byte("transitlab-api-auth-failures"))

// authFailed отвечает на запрос без действующего ключа: 401
// UNAUTHENTICATED и строка журнала сервиса об отказе (причина, адрес
// клиента, метод, путь без строки запроса и первые 8 знаков SHA-256
// предъявленного значения; само значение не пишется). У такого запроса нет
// арендатора, поэтому он не попадает в журнал аудита арендатора. Сверх
// общего предела authFailureRate сервис отвечает 429 без записи в журнал.
func (s *server) authFailed(w http.ResponseWriter, r *http.Request, reason string, digest *[sha256.Size]byte) {
	if wait := s.failures.allow(failureID); wait > 0 {
		writeRateLimited(w, wait)
		return
	}
	attrs := []any{"reason", reason, "remote", r.RemoteAddr, "method", r.Method, "path", r.URL.EscapedPath()}
	if digest != nil {
		attrs = append(attrs, "key_fp", hex.EncodeToString(digest[:4]))
	}
	s.log.Warn("api: authentication failed", attrs...)
	writeError(w, http.StatusUnauthorized, CodeUnauthenticated, authMessage(reason))
}

// authMessage возвращает сообщение ответа 401 для причины отказа reason
// (причина пишется в журнал сервиса как есть): нет ключа или ключ не
// принят.
func authMessage(reason string) string {
	if reason == "missing API key" {
		return "нужен ключ доступа в заголовке X-API-Key"
	}
	return "ключ доступа не принят: он неизвестен серверу или отозван"
}

// denialLog - отметки последних записей аудита об отказах в доступе по
// паре «ключ - причина» для ограничения частоты записей (denialEvery).
// Число отметок ограничено числом ключей и причин; при превышении
// maxDenialMarks отметки сбрасываются.
type denialLog struct {
	now func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// maxDenialMarks - наибольшее число хранимых отметок отказов.
const maxDenialMarks = 10_000

// newDenialLog создаёт журнал отметок отказов с часами now.
func newDenialLog(now func() time.Time) *denialLog {
	return &denialLog{now: now, last: map[string]time.Time{}}
}

// due сообщает, нужно ли записать отказ с ключом id: последняя запись
// старше denialEvery или её нет; при положительном ответе отметка
// обновляется.
func (d *denialLog) due(id string) bool {
	now := d.now()
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.last[id]; ok && now.Sub(t) < denialEvery {
		return false
	}
	if len(d.last) >= maxDenialMarks {
		clear(d.last)
	}
	d.last[id] = now
	return true
}

// denied записывает в журнал аудита арендатора ключа k отказ в доступе
// (действие access.denied) с причиной reason, методом и путём запроса в
// экранированном виде (EscapedPath: %00 и другие управляющие байты
// остаются escape-последовательностями) без строки запроса; значение ключа
// в запись не попадает. Повторные отказы той же пары «ключ - причина»
// записываются не чаще denialEvery. Ошибка записи аудита пишется в журнал
// сервиса и не меняет ответ клиенту.
func (s *server) denied(r *http.Request, k Key, reason string) {
	path := r.URL.EscapedPath()
	s.log.Warn("api: access denied", "tenant", k.TenantID, "actor", k.Name, "role", k.Role.canonical(), "reason", reason, "method", r.Method, "path", path)
	if !s.denials.due(k.TenantID + "\x00" + k.Name + "\x00" + reason) {
		return
	}
	detail := r.Method + " " + path + ": " + reason
	if len(detail) > maxAuditDetail {
		detail = detail[:maxAuditDetail]
	}
	a := actor(k)
	rec := ports.AuditRecord{TenantID: k.TenantID, Actor: a.ID, Role: a.Role, Action: ports.AuditAccessDenied, SourceID: k.SourceID, Detail: detail}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	if _, err := s.engine.RecordAudit(ctx, rec); err != nil {
		s.log.Error("api: audit of access denial failed", "tenant", k.TenantID, "error", err)
	}
}

// securityHeaders добавляет к каждому ответу API заголовки безопасности:
// запрет угадывания типа содержимого, встраивания во фреймы и исполнения
// ответа как страницы (Content-Security-Policy apiCSP), отказ от передачи
// Referer, запрет чтения ответа чужими страницами без CORS
// (Cross-Origin-Resource-Policy), запрет кеширования, а для соединения TLS
// - Strict-Transport-Security.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", apiCSP)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		next.ServeHTTP(w, r)
	})
}

// cors проверяет заголовок Origin браузерных запросов. Запрос без Origin
// (не из браузера или с той же страницы методом GET) и запрос с
// собственного адреса сервиса проходят без изменений. Запрос с адреса из
// AllowedOrigins получает Access-Control-Allow-Origin этого адреса, а
// предварительный запрос OPTIONS - 204 с разрешёнными методами и
// заголовками (X-API-Key, Content-Type; без учётных данных браузера).
// Запрос с любого другого адреса, в том числе Origin: null, - 403
// ORIGIN_FORBIDDEN до аутентификации.
func (s *server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Add("Vary", "Origin")
		same, allowed := s.originAllowed(origin, r.Host)
		if !allowed {
			s.log.Warn("api: cross-origin request refused", "origin", truncate(origin, 200), "method", r.Method, "path", r.URL.EscapedPath())
			writeError(w, http.StatusForbidden, CodeOriginForbidden, "запросы с этого адреса (Origin) не разрешены")
			return
		}
		if !same {
			h.Set("Access-Control-Allow-Origin", origin)
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", "GET, POST, DELETE")
				h.Set("Access-Control-Allow-Headers", HeaderAPIKey+", Content-Type")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// originAllowed разбирает Origin и сообщает, совпадает ли его хост с
// хостом запроса host (same) и разрешён ли он: собственный хост или хост,
// подходящий под шаблон AllowedOrigins (path.Match без учёта регистра).
// Неразбираемый Origin и Origin без хоста не разрешены.
func (s *server) originAllowed(origin, host string) (same, allowed bool) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return false, false
	}
	if strings.EqualFold(u.Host, host) {
		return true, true
	}
	for _, pat := range s.opts.AllowedOrigins {
		if ok, _ := path.Match(strings.ToLower(pat), strings.ToLower(u.Host)); ok {
			return false, true
		}
	}
	return false, false
}

// truncate возвращает не больше n первых байт строки v для журнала.
func truncate(v string, n int) string {
	if len(v) <= n {
		return v
	}
	return v[:n]
}
