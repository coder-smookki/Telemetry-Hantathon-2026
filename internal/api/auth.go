package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"transitlab/internal/ports"
)

// HeaderAPIKey - заголовок запроса с ключом доступа.
const HeaderAPIKey = "X-API-Key"

// QueryAPIKey - параметр запроса с ключом доступа. Принимается только при
// подключении WebSocket, потому что браузерный WebSocket не передаёт
// произвольные заголовки; в остальных маршрутах игнорируется.
const QueryAPIKey = "api_key"

// permission - действие, на которое проверяется роль ключа.
type permission string

// Действия API: чтение рейсов, ТС, потерь связи, карты доказательств,
// наряда и потока изменений; сводка рейсов за дату; приём телематики и
// посещений маяков (для инженера - в том числе загрузка поздней истории);
// завершение рейсов по плановому времени; ручное решение по рейсу; зоны
// помех; пересчёт одного рейса по сохранённой истории (permRecompute) и
// пересчёт интервала (permRecomputeRange); назначение ТС рейсу или выходу
// и предложения по совпадению трека (permAssign); привязка устройства к ТС
// (permBind); переоценка окончательных вердиктов по новой политике
// (permReevaluate); оповещения и их подтверждение (permAlerts); разбор
// наблюдений, не назначенных рейсам; журнал аудита; сведения о
// собственном ключе.
const (
	permRead           permission = "read"
	permSummary        permission = "summary"
	permIngest         permission = "ingest"
	permAdvance        permission = "advance"
	permDecide         permission = "decide"
	permZones          permission = "zones"
	permRecompute      permission = "recompute"
	permRecomputeRange permission = "recompute_range"
	permAssign         permission = "assign"
	permBind           permission = "bind"
	permReevaluate     permission = "reevaluate"
	permAlerts         permission = "alerts"
	permReview         permission = "review"
	permAudit          permission = "audit"
	permSelf           permission = "self"
)

// rolePermissions - матрица разрешений ролей (решения заказчика,
// 28.11.2026): диспетчер (он же контролёр) читает, принимает ручное
// решение, ведёт зоны помех, завершает рейсы, пересчитывает один рейс
// (решения заказчика 2 и 4: поздние данные и подмена ТС после рейса),
// назначает ТС и разбирает свои оповещения; руководитель (и представитель
// администрации) только смотрит сводку и рейсы; инженер данных читает,
// загружает позднюю историю, пересчитывает рейс и интервал, назначает ТС,
// привязывает устройства, переоценивает окончательные вердикты по новой
// политике, разбирает очередь и свои оповещения; источник телематики только
// передаёт данные своего источника. Этапы пересчёта (после горизонта
// исправлений - только инженер с причиной) проверяет ядро. Роль viewer -
// прежнее имя роли руководителя. Отсутствующая пара роль - действие
// означает запрет.
var rolePermissions = map[Role]map[permission]bool{
	RoleManager: {permRead: true, permSummary: true, permSelf: true},
	RoleDispatcher: {permRead: true, permSummary: true, permAdvance: true, permDecide: true, permZones: true, permAudit: true, permSelf: true,
		permRecompute: true, permAssign: true, permAlerts: true},
	RoleEngineer: {permRead: true, permIngest: true, permRecompute: true, permReview: true, permAudit: true, permSelf: true,
		permRecomputeRange: true, permAssign: true, permBind: true, permReevaluate: true, permAlerts: true},
	RoleIngest: {permIngest: true, permSelf: true},
}

// canonical возвращает основное имя роли: viewer - руководитель (manager).
func (r Role) canonical() Role {
	if r == RoleViewer {
		return RoleManager
	}
	return r
}

// allows сообщает, разрешено ли роли действие p; неизвестная роль не имеет
// разрешений.
func (r Role) allows(p permission) bool { return rolePermissions[r.canonical()][p] }

// permissions возвращает разрешения роли по возрастанию имени.
func (r Role) permissions() []string {
	out := []string{}
	for p, ok := range rolePermissions[r.canonical()] {
		if ok {
			out = append(out, string(p))
		}
	}
	slices.Sort(out)
	return out
}

// actor возвращает исполнителя действия по описанию ключа k: имя ключа и
// основное имя роли.
func actor(k Key) ports.Actor {
	return ports.Actor{ID: k.Name, Role: string(k.Role.canonical())}
}

// HashedKeyPrefix - приставка записи файла ключей, в которой хранится не
// значение ключа, а его SHA-256 в hex: "sha256:<64 шестнадцатеричных
// знака>". Так файл ключей не раскрывает ключи при утечке; клиент
// по-прежнему передаёт само значение ключа. Обычные записи (значение
// ключа целиком) остаются допустимыми для локального стенда.
const HashedKeyPrefix = "sha256:"

// errKeyDigest - запись файла ключей с приставкой HashedKeyPrefix не
// содержит ровно 64 шестнадцатеричных знаков.
var errKeyDigest = errors.New("hashed key must be sha256: followed by 64 hex digits")

// configDigest возвращает SHA-256 значения ключа для записи файла ключей
// entry: для записи "sha256:<hex>" - разобранный отпечаток (hashed =
// true), для обычной записи - SHA-256 самой записи. Ошибка errKeyDigest -
// запись с приставкой не разбирается как 64 шестнадцатеричных знака.
func configDigest(entry string) (digest [sha256.Size]byte, hashed bool, err error) {
	rest, ok := strings.CutPrefix(entry, HashedKeyPrefix)
	if !ok {
		return sha256.Sum256([]byte(entry)), false, nil
	}
	raw, derr := hex.DecodeString(rest)
	if derr != nil || len(raw) != sha256.Size {
		return digest, true, errKeyDigest
	}
	copy(digest[:], raw)
	return digest, true, nil
}

// keyName возвращает имя ключа для журнала аудита: заданное имя или роль и
// первые 8 знаков SHA-256 значения ключа digest в hex (значение ключа не
// раскрывается; имя одинаково для обычной и хешированной записи ключа).
func keyName(digest [sha256.Size]byte, k Key) string {
	if k.Name != "" {
		return k.Name
	}
	return string(k.Role.canonical()) + "-" + hex.EncodeToString(digest[:4])
}

// storedKey - ключ доступа в памяти сервиса: SHA-256 значения и описание.
// Значение ключа сервис не хранит.
type storedKey struct {
	digest [sha256.Size]byte
	key    Key
}

// lookup находит ключ по значению value: SHA-256 значения сравнивается с
// отпечатком каждого ключа сравнением постоянного времени, и перебор не
// прерывается на совпадении, поэтому время ответа не зависит от того,
// совпало ли начало отпечатка. Возвращает описание ключа, SHA-256 значения
// и признак находки.
func (s *server) lookup(value string) (Key, [sha256.Size]byte, bool) {
	d := sha256.Sum256([]byte(value))
	found := -1
	for i := range s.keys {
		if subtle.ConstantTimeCompare(d[:], s.keys[i].digest[:]) == 1 && found < 0 {
			found = i
		}
	}
	if found < 0 {
		return Key{}, d, false
	}
	return s.keys[found].key, d, true
}

// keyContext - ключ контекста запроса для описания ключа доступа.
type keyContext struct{}

// digestContext - ключ контекста запроса для SHA-256 значения ключа доступа
// (ведро ограничителя частоты ключа).
type digestContext struct{}

// digestFrom возвращает SHA-256 значения ключа запроса; false - запрос без
// аутентификации.
func digestFrom(ctx context.Context) ([sha256.Size]byte, bool) {
	d, ok := ctx.Value(digestContext{}).([sha256.Size]byte)
	return d, ok
}

// keyFrom возвращает описание ключа доступа, сохранённое аутентификацией в
// контексте; второе значение false, если запрос не аутентифицирован.
func keyFrom(ctx context.Context) (Key, bool) {
	k, ok := ctx.Value(keyContext{}).(Key)
	return k, ok
}

// authenticate возвращает промежуточный обработчик, который находит ключ
// доступа по заголовку X-API-Key (и по параметру api_key, если allowQuery)
// и сохраняет его описание в контексте. Без ключа или с неизвестным ключом
// отвечает 401 UNAUTHENTICATED и пишет отказ в журнал сервиса без значения
// ключа (authFailed); если таких отказов слишком много, отвечает 429
// RATE_LIMITED. Ключ, превысивший свою частоту запросов, получает 429
// RATE_LIMITED с Retry-After. Ключи сравниваются по SHA-256 значения
// сравнением постоянного времени (lookup).
func (s *server) authenticate(allowQuery bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			value := r.Header.Get(HeaderAPIKey)
			if value == "" && allowQuery {
				value = r.URL.Query().Get(QueryAPIKey)
			}
			if value == "" {
				s.authFailed(w, r, "missing API key", nil)
				return
			}
			k, digest, ok := s.lookup(value)
			if !ok {
				s.authFailed(w, r, "unknown API key", &digest)
				return
			}
			if wait := s.limits.allow(digest); wait > 0 {
				writeRateLimited(w, wait)
				return
			}
			ctx := context.WithValue(context.WithValue(r.Context(), keyContext{}, k), digestContext{}, digest)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// require возвращает промежуточный обработчик, который пропускает запрос,
// только если роль ключа разрешает действие p; иначе отвечает 403
// FORBIDDEN и записывает отказ в журнал аудита арендатора ключа (denied).
// Запрос без аутентификации также получает 403.
func (s *server) require(p permission) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k, ok := keyFrom(r.Context())
			if !ok || !k.Role.allows(p) {
				if ok {
					s.denied(r, k, "role "+string(k.Role.canonical())+" lacks permission "+string(p))
				}
				writeError(w, http.StatusForbidden, CodeForbidden, fmt.Sprintf("роли %q не разрешено действие %s", k.Role, p))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
