package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeWebDir создаёт каталог собранного клиента с index.html, файлом
// assets/, служебным рабочим и манифестом.
func writeWebDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"index.html":           "<!doctype html><title>Transit Lab</title>",
		"assets/index-abc.js":  "console.log(1)",
		"sw.js":                "self.addEventListener('fetch', () => {})",
		"manifest.webmanifest": `{"name": "Transit Lab"}`,
	}
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestOpenWeb проверяет открытие каталога клиента: пустой путь выключает
// клиент, каталог без index.html и несуществующий каталог - ошибка
// конфигурации.
func TestOpenWeb(t *testing.T) {
	if fsys, err := openWeb(""); fsys != nil || err != nil {
		t.Fatalf("empty dir: fsys=%v err=%v", fsys, err)
	}
	for name, dir := range map[string]string{"no index": t.TempDir(), "missing": filepath.Join(t.TempDir(), "nope")} {
		if _, err := openWeb(dir); !errors.Is(err, errConfig) {
			t.Errorf("%s: err = %v, want errConfig", name, err)
		}
	}
	if fsys, err := openWeb(writeWebDir(t)); fsys == nil || err != nil {
		t.Fatalf("built dir: fsys=%v err=%v", fsys, err)
	}
}

// TestWithWebRoutes проверяет разделение запросов: пути API уходят в
// обработчик API с любым методом, файлы клиента отдаются с нужными
// заголовками кеширования и типа, каталоги, отсутствующие файлы и выход за
// пределы каталога - 404, запись в пути клиента - 405.
func TestWithWebRoutes(t *testing.T) {
	fsys, err := openWeb(writeWebDir(t))
	if err != nil {
		t.Fatal(err)
	}
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		io.WriteString(w, "api "+r.Method+" "+r.URL.Path)
	})
	h := withWeb(apiHandler, fsys)
	cases := []struct {
		method, path string
		want         int
		body         string
		cache        string
		ctype        string
	}{
		{http.MethodGet, "/", http.StatusOK, "<title>Transit Lab</title>", "no-cache", "text/html"},
		{http.MethodHead, "/", http.StatusOK, "", "no-cache", "text/html"},
		{http.MethodGet, "/index.html", http.StatusMovedPermanently, "", "", ""},
		{http.MethodGet, "/assets/index-abc.js", http.StatusOK, "console.log(1)", webCacheImmutable, "text/javascript"},
		{http.MethodGet, "/sw.js", http.StatusOK, "addEventListener", "no-cache", "text/javascript"},
		{http.MethodGet, "/manifest.webmanifest", http.StatusOK, "Transit Lab", "no-cache", "application/manifest+json"},
		{http.MethodGet, "/assets/", http.StatusNotFound, "", "", ""},
		{http.MethodGet, "/assets", http.StatusNotFound, "", "", ""},
		{http.MethodGet, "/missing.js", http.StatusNotFound, "", "", ""},
		{http.MethodGet, "/../../etc/passwd", http.StatusNotFound, "", "", ""},
		{http.MethodPost, "/", http.StatusMethodNotAllowed, "", "", ""},
		{http.MethodGet, "/healthz", http.StatusTeapot, "api GET /healthz", "", ""},
		{http.MethodGet, "/readyz", http.StatusTeapot, "api GET /readyz", "", ""},
		{http.MethodGet, "/api", http.StatusTeapot, "api GET /api", "", ""},
		{http.MethodPost, "/api/v1/telemetry", http.StatusTeapot, "api POST /api/v1/telemetry", "", ""},
		{http.MethodGet, "/api/v1/ws", http.StatusTeapot, "api GET /api/v1/ws", "", ""},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, "http://example.test"+tc.path, nil)
		req.URL.Path = tc.path
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		res := rec.Result()
		body, _ := io.ReadAll(res.Body)
		if res.StatusCode != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, res.StatusCode, tc.want)
			continue
		}
		if tc.body != "" && !strings.Contains(string(body), tc.body) {
			t.Errorf("%s %s: body %q, want %q", tc.method, tc.path, body, tc.body)
		}
		if tc.cache != "" && res.Header.Get("Cache-Control") != tc.cache {
			t.Errorf("%s %s: Cache-Control %q, want %q", tc.method, tc.path, res.Header.Get("Cache-Control"), tc.cache)
		}
		if tc.ctype != "" && !strings.HasPrefix(res.Header.Get("Content-Type"), tc.ctype) {
			t.Errorf("%s %s: Content-Type %q, want %q", tc.method, tc.path, res.Header.Get("Content-Type"), tc.ctype)
		}
		if tc.want == http.StatusOK && res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s: no nosniff header", tc.method, tc.path)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "http://example.test/index.html", nil)
	rec := httptest.NewRecorder()
	withWeb(apiHandler, nil).ServeHTTP(rec, req)
	if rec.Code != http.StatusTeapot || !strings.Contains(rec.Body.String(), "api GET /index.html") {
		t.Fatalf("withWeb without a client must pass every path to the API handler: %d %q", rec.Code, rec.Body.String())
	}
}

// TestWebDirConfinesSymlinks проверяет, что символическая ссылка из каталога
// клиента на файл вне его не отдаётся: каталог открыт через os.OpenRoot.
func TestWebDirConfinesSymlinks(t *testing.T) {
	dir := writeWebDir(t)
	secret := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(secret, []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(dir, "leak")); err != nil {
		t.Skipf("symlinks are not supported here: %v", err)
	}
	fsys, err := openWeb(dir)
	if err != nil {
		t.Fatal(err)
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) })
	rec := httptest.NewRecorder()
	withWeb(api, fsys).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test/leak", nil))
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "outside") {
		t.Fatalf("symlink out of the web dir served: %d %q", rec.Code, rec.Body.String())
	}
}

// deadlineRecorder - ответ, который считает установку сроков чтения и
// записи через http.ResponseController.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	reads, writes int
}

func (d *deadlineRecorder) SetReadDeadline(time.Time) error  { d.reads++; return nil }
func (d *deadlineRecorder) SetWriteDeadline(time.Time) error { d.writes++; return nil }

// TestWebResponsesAreHardened проверяет заголовки защиты и сроки ввода-вывода
// ответов клиента: index.html, файл assets/ и отсутствующий файл несут
// Content-Security-Policy без встраивания в чужие фреймы, с запросами и
// WebSocket только к своему адресу и тайлам (без схем ws: и wss: для любого
// хоста), X-Frame-Options: DENY и Referrer-Policy с адресом сайта для
// сервера тайлов, и для каждого ответа заданы сроки чтения и записи.
func TestWebResponsesAreHardened(t *testing.T) {
	fsys, err := openWeb(writeWebDir(t))
	if err != nil {
		t.Fatal(err)
	}
	h := withWeb(http.NotFoundHandler(), fsys)
	for _, p := range []string{"/", "/assets/index-abc.js", "/missing.js"} {
		rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://example.test"+p, nil))
		csp := rec.Header().Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors 'none'") || !strings.Contains(csp, "script-src 'self'") || rec.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("%s: CSP %q, X-Frame-Options %q", p, csp, rec.Header().Get("X-Frame-Options"))
		}
		if !strings.Contains(csp, "connect-src 'self' https://tile.openstreetmap.org;") || strings.Contains(csp, " ws:") || strings.Contains(csp, " wss:") {
			t.Errorf("%s: connect-src allows WebSocket or requests to any host: %q", p, csp)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Errorf("%s: Referrer-Policy %q: tile requests need the site origin as Referer", p, got)
		}
		if rec.reads != 1 || rec.writes != 1 {
			t.Errorf("%s: read deadlines %d, write deadlines %d, want 1 and 1", p, rec.reads, rec.writes)
		}
	}
}

// TestRunServesWebClient проверяет сервис с -web-dir: клиент отдаётся с
// корня, API и проверка здоровья работают на том же адресе.
func TestRunServesWebClient(t *testing.T) {
	_, planPath := testPlan(t)
	keys := writeKeys(t, `{"`+testViewerKey+`": {"role": "viewer", "tenant_id": "default"}}`)
	cfg := config{Listen: "127.0.0.1:0", PlanPath: planPath, KeysPath: keys, TenantID: "default", PolicyID: "test",
		ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1, ShutdownTimeout: 5 * time.Second, WebDir: writeWebDir(t)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var addr string
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("server did not start")
	}
	for path, want := range map[string]int{"/": http.StatusOK, "/healthz": http.StatusOK, "/api/v1/trips": http.StatusUnauthorized, "/nope": http.StatusNotFound} {
		resp, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s: status %d, want %d", path, resp.StatusCode, want)
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
	cfg.WebDir = t.TempDir()
	if err := run(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil); !errors.Is(err, errConfig) {
		t.Fatalf("web dir without index.html: err = %v, want errConfig", err)
	}
}
