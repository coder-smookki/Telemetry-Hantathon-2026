package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"sync"
	"time"
)

// HeaderIdempotencyKey - заголовок запроса с ключом идемпотентности одного
// действия пользователя (ручное решение, назначение ТС, переоценка).
const HeaderIdempotencyKey = "Idempotency-Key"

// Пределы хранилища идемпотентности: срок хранения ответа, наибольшее число
// хранимых завершённых записей, наибольший суммарный размер хранимых тел
// ответов и наибольший размер одного хранимого тела. Сверх пределов числа и
// суммы вытесняются самые старые записи; ответ больше предела одного тела
// не хранится, и повтор выполняется заново (ядро распознаёт повтор ручного
// решения по ManualDecision.IdempotencyKey).
const (
	idempotencyTTL          = 24 * time.Hour
	maxIdempotencyEntries   = 10_000
	maxIdempotencyBytes     = 64 << 20
	maxIdempotencyBodyBytes = 1 << 20
)

// idempotencyPattern - допустимое значение заголовка Idempotency-Key.
var idempotencyPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{8,128}$`)

// errIdempotencyMismatch - ключ идемпотентности уже использован тем же
// ключом доступа для запроса с другим содержанием.
var errIdempotencyMismatch = errors.New("api: idempotency key reused with another request")

// idemEntry - запись ключа идемпотентности: отпечаток содержания запроса,
// признак завершения первого запроса (done закрывается), сохранённый
// успешный ответ (статус, тип содержимого, тело) и момент сохранения.
type idemEntry struct {
	digest      [sha256.Size]byte
	done        chan struct{}
	stored      bool
	status      int
	contentType string
	body        []byte
	at          time.Time
}

// idempotencyStore - ответы на запросы с заголовком Idempotency-Key по
// паре (арендатор и имя ключа доступа, значение заголовка): повтор того же
// запроса получает первый успешный ответ без второго изменения, запрос с
// тем же значением и другим содержанием - отказ, одновременный повтор
// ждёт завершения первого. Хранятся только успешные ответы (2xx): после
// ошибки повтор выполняется заново. Записи живут idempotencyTTL; число
// завершённых записей и суммарный размер их тел ограничены
// (maxIdempotencyEntries, maxIdempotencyBytes). Хранилище - память
// процесса: после перезапуска повтор ручного решения распознаёт ядро по
// ManualDecision.IdempotencyKey.
type idempotencyStore struct {
	now func() time.Time

	mu      sync.Mutex
	entries map[string]*idemEntry
	order   []string
	bytes   int
}

// newIdempotencyStore создаёт пустое хранилище с часами now.
func newIdempotencyStore(now func() time.Time) *idempotencyStore {
	return &idempotencyStore{now: now, entries: map[string]*idemEntry{}}
}

// begin резервирует ключ id для запроса с отпечатком digest. Возвращает
// новую запись (запрос выполняется и затем вызывает finish) или
// сохранённую запись для повтора (replay = true). Тот же ключ с другим
// отпечатком - errIdempotencyMismatch; отмена ctx во время ожидания
// одновременного запроса - ошибка контекста.
func (s *idempotencyStore) begin(ctx context.Context, id string, digest [sha256.Size]byte) (*idemEntry, bool, error) {
	for {
		s.mu.Lock()
		s.purgeLocked()
		e, ok := s.entries[id]
		if !ok {
			e = &idemEntry{digest: digest, done: make(chan struct{})}
			s.entries[id] = e
			s.mu.Unlock()
			return e, false, nil
		}
		if e.digest != digest {
			s.mu.Unlock()
			return nil, false, errIdempotencyMismatch
		}
		if e.stored {
			s.mu.Unlock()
			return e, true, nil
		}
		done := e.done
		s.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

// finish завершает запрос записи e: успешный ответ (2xx) не больше
// maxIdempotencyBodyBytes сохраняется для повторов, иначе запись удаляется,
// и повтор выполнится заново. Ожидающие повторы будятся в обоих случаях.
func (s *idempotencyStore) finish(id string, e *idemEntry, status int, contentType string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status >= 200 && status < 300 && len(body) <= maxIdempotencyBodyBytes {
		e.stored, e.status, e.contentType, e.body, e.at = true, status, contentType, bytes.Clone(body), s.now()
		s.order = append(s.order, id)
		s.bytes += len(e.body)
		for len(s.order) > maxIdempotencyEntries || s.bytes > maxIdempotencyBytes {
			s.evictLocked()
		}
	} else if s.entries[id] == e {
		delete(s.entries, id)
	}
	close(e.done)
}

// purgeLocked удаляет завершённые записи старше idempotencyTTL (от самых
// старых). Вызывается под мьютексом.
func (s *idempotencyStore) purgeLocked() {
	now := s.now()
	for len(s.order) > 0 {
		e, ok := s.entries[s.order[0]]
		if ok && e.stored && now.Sub(e.at) < idempotencyTTL {
			return
		}
		s.evictLocked()
	}
}

// evictLocked удаляет самую старую завершённую запись очереди. Вызывается
// под мьютексом.
func (s *idempotencyStore) evictLocked() {
	id := s.order[0]
	s.order = s.order[1:]
	if e, ok := s.entries[id]; ok && e.stored {
		s.bytes -= len(e.body)
		delete(s.entries, id)
	}
}

// captureWriter передаёт ответ дальше и запоминает его статус и тело для
// хранилища идемпотентности.
type captureWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

// WriteHeader запоминает статус ответа.
func (c *captureWriter) WriteHeader(status int) {
	if c.status == 0 {
		c.status = status
	}
	c.ResponseWriter.WriteHeader(status)
}

// Write запоминает тело ответа.
func (c *captureWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	c.body.Write(p)
	return c.ResponseWriter.Write(p)
}

// idempotencyKey возвращает значение заголовка Idempotency-Key запроса r;
// пусто - заголовка нет. Значение не по формату - ошибка 400
// INVALID_PARAMETER.
func idempotencyKey(r *http.Request) (string, *requestError) {
	value := r.Header.Get(HeaderIdempotencyKey)
	if value != "" && !idempotencyPattern.MatchString(value) {
		return "", badRequest(CodeInvalidParameter, "заголовок Idempotency-Key: от 8 до 128 символов из [A-Za-z0-9._:-]")
	}
	return value, nil
}

// idempotent выполняет run с учётом ключа идемпотентности value (значение
// заголовка Idempotency-Key, уже проверенное idempotencyKey) ключа доступа
// k: пустое значение - run выполняется как обычно; повтор с тем же
// содержанием (op и content, кодируются в JSON) - первый успешный ответ без
// вызова run; то же значение с другим содержанием - 422
// IDEMPOTENCY_KEY_REUSED; истечение срока ожидания одновременного повтора
// - 503 TIMEOUT.
func (s *server) idempotent(w http.ResponseWriter, r *http.Request, k Key, value, op string, content any, run func(w http.ResponseWriter)) {
	if value == "" {
		run(w)
		return
	}
	raw, err := json.Marshal(content)
	if err != nil {
		writeError(w, http.StatusInternalServerError, CodeInternal, "внутренняя ошибка сервера")
		return
	}
	digest := sha256.Sum256(append([]byte(op+"\x00"), raw...))
	id := k.TenantID + "\x00" + k.Name + "\x00" + value
	e, replay, err := s.idem.begin(r.Context(), id, digest)
	switch {
	case errors.Is(err, errIdempotencyMismatch):
		writeError(w, http.StatusUnprocessableEntity, CodeIdempotencyReused, "ключ Idempotency-Key уже использован для запроса с другим содержанием")
		return
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, CodeTimeout, "срок обработки запроса истёк")
		return
	case replay:
		h := w.Header()
		h.Set("Content-Type", e.contentType)
		h.Set("Cache-Control", "no-store")
		w.WriteHeader(e.status)
		_, _ = w.Write(e.body)
		return
	}
	cw := &captureWriter{ResponseWriter: w}
	defer func() {
		s.idem.finish(id, e, cw.status, cw.Header().Get("Content-Type"), cw.body.Bytes())
	}()
	run(cw)
}
