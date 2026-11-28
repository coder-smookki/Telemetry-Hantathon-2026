package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"transitlab/internal/api"
)

// TestAPIOptions проверяет настройки API по флагам: -rate-limit 0
// выключает ограничение частоты, заданная частота и всплеск передаются как
// есть, шаблоны -allowed-origin проверяются при запуске.
func TestAPIOptions(t *testing.T) {
	keys := map[string]api.Key{testDispatcherKey: {Role: api.RoleDispatcher, TenantID: "default"}}
	o, err := apiOptions(config{RateLimit: 0, RateBurst: 10}, keys)
	if err != nil || o.RateLimit >= 0 {
		t.Fatalf("rate limit 0 must disable the limiter: %+v %v", o.RateLimit, err)
	}
	o, err = apiOptions(config{RateLimit: 25, RateBurst: 50, AllowedOrigins: listFlag{"dispatch.example.ru", "*.example.ru"}}, keys)
	if err != nil || o.RateLimit != 25 || o.RateBurst != 50 || len(o.AllowedOrigins) != 2 {
		t.Fatalf("options %+v %v", o, err)
	}
	if _, err := apiOptions(config{RateLimit: 1, AllowedOrigins: listFlag{"[bad"}}, keys); !errors.Is(err, errConfig) {
		t.Fatalf("bad origin pattern: %v", err)
	}
	if _, err := apiOptions(config{RateLimit: 1, RateBurst: -1}, keys); !errors.Is(err, errConfig) {
		t.Fatalf("negative burst: %v", err)
	}
}

// TestKeysFile проверяет файл ключей: хешированная запись sha256:<hex> и
// список устройств ключа источника читаются; ключ ingest без devices
// отклоняется без раскрытия значения ключа; файл, читаемый другими
// пользователями, с открытыми ключами даёт предупреждение, а файл 0600 или
// только с хешированными записями - нет.
func TestKeysFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sum := sha256.Sum256([]byte(testDispatcherKey))
	hashed := `{"sha256:` + hex.EncodeToString(sum[:]) + `": {"role": "dispatcher", "tenant_id": "default"}, ` +
		`"ingest-key-0000000001": {"role": "ingest", "tenant_id": "default", "source_id": "sim", "devices": ["SYN-V*"]}}`
	p := write("keys.json", hashed, 0o600)
	keys, err := readKeys(p)
	if err != nil || len(keys) != 2 || len(keys["ingest-key-0000000001"].Devices) != 1 {
		t.Fatalf("keys %+v %v", keys, err)
	}
	if w := keysFileWarning(p, keys); w != "" {
		t.Fatalf("0600 file warned: %s", w)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if w := keysFileWarning(p, keys); !strings.Contains(w, "readable by other users") {
		t.Fatalf("world-readable plain keys: %q", w)
	}
	onlyHashed := map[string]api.Key{"sha256:" + hex.EncodeToString(sum[:]): {Role: api.RoleDispatcher, TenantID: "default"}}
	if w := keysFileWarning(p, onlyHashed); w != "" {
		t.Fatalf("hashed-only keys warned: %s", w)
	}
	bad := write("bad.json", `{"ingest-key-secret-0001": {"role": "ingest", "tenant_id": "default", "source_id": "sim"}}`, 0o600)
	if _, err := readKeys(bad); !errors.Is(err, errConfig) || strings.Contains(err.Error(), "ingest-key-secret-0001") || !strings.Contains(err.Error(), "devices") {
		t.Fatalf("ingest key without devices: %v", err)
	}
}
