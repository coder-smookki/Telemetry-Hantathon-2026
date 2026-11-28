package bus

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/nats-io/nats.go"
)

// Переменные окружения учётных данных NATS: EnvUser и EnvPass - имя и
// пароль пользователя сервера NATS (у каждого процесса свой пользователь с
// минимальными правами, см. deploy/nats/nats.conf), EnvCreds - путь к
// файлу учётных данных JWT и nkey для серверов с операторскими учётными
// записями.
const (
	EnvUser  = "NATS_USER"
	EnvPass  = "NATS_PASSWORD"
	EnvCreds = "NATS_CREDS"
)

// Приставки адресов ответов (inbox) служб: у каждого пользователя NATS
// своя приставка, и права подписки пользователя ограничены ею (см.
// deploy/nats/nats.conf), поэтому служба не может читать ответы и
// доставки, адресованные другой службе.
const (
	InboxAPI    = "_INBOX_transitlab_api"
	InboxIngest = "_INBOX_transitlab_ingest"
)

// ErrCredentials возвращается AuthOptions при недопустимом способе передачи
// учётных данных NATS.
var ErrCredentials = errors.New("bus: invalid NATS credentials configuration")

// AuthOptions возвращает параметры аутентификации подключения к NATS по
// адресу servers (один адрес или несколько через запятую) из окружения
// getenv: файл учётных данных EnvCreds или пара EnvUser и EnvPass; без
// них - подключение без аутентификации (локальный стенд и тесты). Учётные
// данные в самом адресе запрещены: адрес попадает в журналы, справку и
// сообщения об ошибках. Значения учётных данных в ошибки не попадают.
// ErrCredentials - в адресе есть имя или пароль, задан только один из
// EnvUser и EnvPass или заданы оба способа сразу.
func AuthOptions(servers string, getenv func(string) string) ([]nats.Option, error) {
	for _, s := range strings.Split(servers, ",") {
		u, err := url.Parse(strings.TrimSpace(s))
		if err == nil && u.User != nil {
			return nil, fmt.Errorf("%w: the NATS address must not contain credentials; set %s and %s or %s", ErrCredentials, EnvUser, EnvPass, EnvCreds)
		}
	}
	user, pass, creds := getenv(EnvUser), getenv(EnvPass), getenv(EnvCreds)
	switch {
	case creds != "" && (user != "" || pass != ""):
		return nil, fmt.Errorf("%w: set either %s or %s and %s, not both", ErrCredentials, EnvCreds, EnvUser, EnvPass)
	case creds != "":
		return []nats.Option{nats.UserCredentials(creds)}, nil
	case (user == "") != (pass == ""):
		return nil, fmt.Errorf("%w: %s and %s must be set together", ErrCredentials, EnvUser, EnvPass)
	case user != "":
		return []nats.Option{nats.UserInfo(user, pass)}, nil
	}
	return nil, nil
}
