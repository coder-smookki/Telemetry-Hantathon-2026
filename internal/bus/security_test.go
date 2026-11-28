package bus

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"transitlab/internal/ports"
)

// TestPublishRejectsOversizedBeforePublishing проверяет security-02 в
// режиме брокера: сообщение, которое с заголовками больше предела
// сервера, отклоняется ошибкой ports.ErrRecordTooLarge с номером сообщения
// до публикации любого сообщения пачки. Публикатор без JetStream упал бы
// при первой публикации, поэтому успешный возврат ошибки доказывает, что
// маленькое первое сообщение не отправлено.
func TestPublishRejectsOversizedBeforePublishing(t *testing.T) {
	p := &Publisher{classify: ClassifyByEventTime(DefaultLateAfter), limit: func() int64 { return 4096 }}
	small := ports.RawMessage{TenantID: "t1", SourceID: "sim", Format: "point-json", Payload: []byte(`{"vehicle_id":"B1"}`)}
	big := small
	big.Payload = append([]byte(`{"vehicle_id":"B1","pad":"`), append(bytes.Repeat([]byte("x"), 4000), []byte(`"}`)...)...)
	_, err := p.Publish(context.Background(), []ports.RawMessage{small, big}, time.Now())
	if !errors.Is(err, ports.ErrRecordTooLarge) || !strings.Contains(err.Error(), "message 1") || !strings.Contains(err.Error(), "4096") {
		t.Fatalf("err = %v", err)
	}
	nm, err := p.message(small, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if size := messageBytes(nm, MessageID(small)); size <= int64(len(small.Payload)) || size > 4096 {
		t.Fatalf("estimated size %d", size)
	}
}

// TestAuthOptions проверяет учётные данные NATS из окружения: пара имени
// и пароля, файл учётных данных, подключение без аутентификации; запрет
// учётных данных в адресе, неполной пары и двух способов сразу; значения
// не попадают в текст ошибки.
func TestAuthOptions(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	cases := []struct {
		name    string
		url     string
		env     map[string]string
		options int
		ok      bool
	}{
		{"none", "nats://127.0.0.1:4222", nil, 0, true},
		{"user and password", "nats://nats:4222", map[string]string{EnvUser: "transitlab-api", EnvPass: "pw-secret-1"}, 1, true},
		{"creds file", "nats://nats:4222", map[string]string{EnvCreds: "/run/secrets/api.creds"}, 1, true},
		{"password in url", "nats://transitlab-api:pw-secret-1@nats:4222", nil, 0, false},
		{"user in second url", "nats://a:4222, nats://u@b:4222", nil, 0, false},
		{"user without password", "nats://nats:4222", map[string]string{EnvUser: "transitlab-api"}, 0, false},
		{"password without user", "nats://nats:4222", map[string]string{EnvPass: "pw-secret-1"}, 0, false},
		{"both ways", "nats://nats:4222", map[string]string{EnvCreds: "/c", EnvUser: "u", EnvPass: "pw-secret-1"}, 0, false},
	}
	for _, c := range cases {
		opts, err := AuthOptions(c.url, env(c.env))
		if (err == nil) != c.ok || len(opts) != c.options {
			t.Errorf("%s: options %d err %v", c.name, len(opts), err)
		}
		if err != nil && (!errors.Is(err, ErrCredentials) || strings.Contains(err.Error(), "pw-secret-1")) {
			t.Errorf("%s: error %v", c.name, err)
		}
	}
}
