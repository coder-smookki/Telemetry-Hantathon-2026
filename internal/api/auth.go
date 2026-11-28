package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
)

// HeaderAPIKey - заголовок запроса с ключом доступа.
const HeaderAPIKey = "X-API-Key"

// QueryAPIKey - параметр запроса с ключом доступа. Принимается только при
// подключении WebSocket, потому что браузерный WebSocket не передаёт
// произвольные заголовки; в остальных маршрутах игнорируется.
const QueryAPIKey = "api_key"

// permission - действие, на которое проверяется роль ключа.
type permission string

// Действия API: чтение рейсов, ТС, потерь связи и потока изменений; приём
// телематики; завершение рейсов по плановому времени; разбор наблюдений,
// не назначенных рейсам.
const (
	permRead    permission = "read"
	permIngest  permission = "ingest"
	permAdvance permission = "advance"
	permReview  permission = "review"
)

// rolePermissions - матрица разрешений ролей. Отсутствующая пара роль -
// действие означает запрет.
var rolePermissions = map[Role]map[permission]bool{
	RoleViewer:     {permRead: true},
	RoleDispatcher: {permRead: true, permIngest: true, permAdvance: true, permReview: true},
	RoleIngest:     {permIngest: true},
}

// allows сообщает, разрешено ли роли действие p; неизвестная роль не имеет
// разрешений.
func (r Role) allows(p permission) bool { return rolePermissions[r][p] }

// keyContext - ключ контекста запроса для описания ключа доступа.
type keyContext struct{}

// keyFrom возвращает описание ключа доступа, сохранённое аутентификацией в
// контексте; второе значение false, если запрос не аутентифицирован.
func keyFrom(ctx context.Context) (Key, bool) {
	k, ok := ctx.Value(keyContext{}).(Key)
	return k, ok
}

// authenticate возвращает промежуточный обработчик, который находит ключ
// доступа по заголовку X-API-Key (и по параметру api_key, если allowQuery)
// и сохраняет его описание в контексте. Без ключа или с неизвестным ключом
// отвечает 401 UNAUTHENTICATED. Ключи сравниваются по SHA-256 значения.
func (s *server) authenticate(allowQuery bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			value := r.Header.Get(HeaderAPIKey)
			if value == "" && allowQuery {
				value = r.URL.Query().Get(QueryAPIKey)
			}
			if value == "" {
				writeError(w, http.StatusUnauthorized, CodeUnauthenticated, "missing API key")
				return
			}
			k, ok := s.keys[sha256.Sum256([]byte(value))]
			if !ok {
				writeError(w, http.StatusUnauthorized, CodeUnauthenticated, "unknown API key")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyContext{}, k)))
		})
	}
}

// require возвращает промежуточный обработчик, который пропускает запрос,
// только если роль ключа разрешает действие p; иначе отвечает 403
// FORBIDDEN. Запрос без аутентификации также получает 403.
func (s *server) require(p permission) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			k, ok := keyFrom(r.Context())
			if !ok || !k.Role.allows(p) {
				writeError(w, http.StatusForbidden, CodeForbidden, fmt.Sprintf("role %q is not allowed to %s", k.Role, p))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
