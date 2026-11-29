package api

import (
	"net/http"
	"strconv"
	"sync"
)

// Пределы одновременной работы по умолчанию: пачки телематики в обработке
// на один ключ и на весь сервис (каждая пачка держит тело в памяти) и
// открытые потоки WebSocket на ключ, на арендатора и на весь сервис (каждый
// поток держит очередь уведомлений и сверяется с ядром).
const (
	DefaultMaxIngestPerKey = 4
	DefaultMaxIngest       = 16
	DefaultWSMaxPerKey     = 8
	DefaultWSMaxPerTenant  = 256
	DefaultWSMax           = 1024
)

// ingestTokenBytes - размер тела пачки телематики, за который ключ
// расходует один маркер частоты запросов сверх маркера самого запроса:
// крупная пачка расходует столько же, сколько много мелких.
const ingestTokenBytes = 64 << 10

// maxBeaconRecords - наибольшее число посещений маяков в одной пачке:
// посещения одного устройства сохраняются упорядоченными, и огромная пачка
// одного устройства держала бы хранилище занятым.
const maxBeaconRecords = 10_000

// Области предела одновременной работы: ключ, арендатор и весь сервис.
const (
	scopeKey    = "key"
	scopeTenant = "tenant"
	scopeTotal  = "total"
)

// slots - счётчики одновременно выполняемой работы по ключу, по арендатору
// и в сумме с пределами perKey, perTenant и total (0 - без предела).
// Безопасен для конкурентного использования; записи с нулём удаляются,
// поэтому число записей ограничено числом одновременно работающих ключей.
type slots struct {
	perKey, perTenant, total int

	mu       sync.Mutex
	byKey    map[string]int
	byTenant map[string]int
	n        int
}

// newSlots создаёт счётчики с пределами perKey, perTenant и total.
func newSlots(perKey, perTenant, total int) *slots {
	return &slots{perKey: perKey, perTenant: perTenant, total: total, byKey: map[string]int{}, byTenant: map[string]int{}}
}

// acquire занимает место для ключа key арендатора tenant и возвращает
// функцию освобождения; при достигнутом пределе возвращает nil и область
// предела (scopeKey, scopeTenant или scopeTotal).
func (s *slots) acquire(tenant, key string) (func(), string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.perKey > 0 && s.byKey[key] >= s.perKey:
		return nil, scopeKey
	case s.perTenant > 0 && s.byTenant[tenant] >= s.perTenant:
		return nil, scopeTenant
	case s.total > 0 && s.n >= s.total:
		return nil, scopeTotal
	}
	s.byKey[key]++
	s.byTenant[tenant]++
	s.n++
	var once sync.Once
	return func() { once.Do(func() { s.release(tenant, key) }) }, ""
}

// release освобождает место ключа key арендатора tenant.
func (s *slots) release(tenant, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.byKey[key]--; s.byKey[key] <= 0 {
		delete(s.byKey, key)
	}
	if s.byTenant[tenant]--; s.byTenant[tenant] <= 0 {
		delete(s.byTenant, tenant)
	}
	s.n--
}

// keySlot - идентификатор ключа k для счётчиков: арендатор и имя ключа
// (имена уникальны в пределах арендатора, см. Options.Validate).
func keySlot(k Key) string {
	return k.TenantID + "\x00" + k.Name
}

// scopeLabel возвращает описание предела scope для сообщения: «для этого
// ключа» или «у этого арендатора».
func scopeLabel(scope string) string {
	if scope == scopeTenant {
		return "у этого арендатора"
	}
	return "для этого ключа"
}

// writeBusy отвечает на запрос сверх предела одновременной работы: предел
// ключа или арендатора - 429 RATE_LIMITED, предел сервиса - 503 с кодом
// code; оба ответа с Retry-After.
func writeBusy(w http.ResponseWriter, scope, code, what string) {
	w.Header().Set("Retry-After", strconv.Itoa(1))
	if scope == scopeTotal {
		writeError(w, http.StatusServiceUnavailable, code, "слишком много "+what+" в обработке на сервисе, повторите позже")
		return
	}
	writeError(w, http.StatusTooManyRequests, CodeRateLimited, "слишком много "+what+" в обработке "+scopeLabel(scope)+", повторите позже")
}
