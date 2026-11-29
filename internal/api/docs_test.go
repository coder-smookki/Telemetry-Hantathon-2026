package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	contract "transitlab/api"
)

// docsRef - атрибут src или href страницы документации.
var docsRef = regexp.MustCompile(`(?i)\s(?:src|href)\s*=\s*"([^"]*)"`)

// TestOpenAPIServed проверяет /api/openapi.yaml: без ключа 200, тип
// application/yaml, Cache-Control: no-cache, политика apiCSP, тело равно
// встроенному файлу и файлу api/openapi.yaml, повтор с If-None-Match - 304.
func TestOpenAPIServed(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	rec := do(t, h, http.MethodGet, "/api/openapi.yaml", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	for name, want := range map[string]string{
		"Content-Type":            "application/yaml",
		"Cache-Control":           "no-cache",
		"Content-Security-Policy": apiCSP,
		"X-Content-Type-Options":  "nosniff",
	} {
		if got := rec.Header().Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	embedded, err := contract.Files.ReadFile("openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rec.Body.Bytes(), embedded) || !bytes.Equal(embedded, onDisk) {
		t.Error("served openapi.yaml differs from the embedded file or api/openapi.yaml")
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/openapi.yaml", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
		t.Errorf("If-None-Match: status = %d, body %d bytes, want 304 without body", rec.Code, rec.Body.Len())
	}
}

// TestDocsPage проверяет страницу Swagger UI: /api/docs перенаправляет на
// /api/docs/, страница и все её файлы отдаются без ключа с политикой
// docsCSP и верными типами, страница ссылается только на файлы того же
// каталога и не содержит встроенных скриптов и стилей, а init.js
// загружает контракт с того же адреса.
func TestDocsPage(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	rec := do(t, h, http.MethodGet, "/api/docs", "", "", "")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/api/docs/" {
		t.Fatalf("/api/docs: status = %d, Location = %q, want 301 to /api/docs/", rec.Code, rec.Header().Get("Location"))
	}
	rec = do(t, h, http.MethodGet, "/api/docs/", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("/api/docs/: status = %d, want 200", rec.Code)
	}
	checkDocsHeaders(t, "/api/docs/", rec.Header(), "text/html; charset=utf-8")
	page := rec.Body.String()
	if strings.Contains(page, "<style") || strings.Contains(page, "style=") || regexp.MustCompile(`<script(?:\s[^>]*)?>\s*[^<\s]`).MatchString(page) {
		t.Error("page has an inline script or style")
	}
	refs := docsRef.FindAllStringSubmatch(page, -1)
	if len(refs) < 3 {
		t.Fatalf("page references %d files, want the stylesheet and both scripts", len(refs))
	}
	types := map[string]string{".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".png": "image/png"}
	for _, m := range refs {
		ref := m[1]
		if ref == "" || strings.ContainsAny(ref, ":/?#\\") || strings.HasPrefix(ref, ".") {
			t.Errorf("page references a non-local file %q", ref)
			continue
		}
		res := do(t, h, http.MethodGet, "/api/docs/"+ref, "", "", "")
		if res.Code != http.StatusOK || res.Body.Len() == 0 {
			t.Errorf("%s: status = %d, %d bytes", ref, res.Code, res.Body.Len())
			continue
		}
		checkDocsHeaders(t, ref, res.Header(), types[ref[strings.LastIndexByte(ref, '.'):]])
	}
	init := do(t, h, http.MethodGet, "/api/docs/init.js", "", "", "").Body.String()
	for _, want := range []string{"url: '/api/openapi.yaml'", "persistAuthorization: true", "tryItOutEnabled: true", "deepLinking: true", "validatorUrl: null"} {
		if !strings.Contains(init, want) {
			t.Errorf("init.js lacks %q", want)
		}
	}
	for _, bad := range []string{"'unsafe-inline'", "'unsafe-eval'", "http:", "https:", "*"} {
		if strings.Contains(docsCSP, bad) {
			t.Errorf("docsCSP allows %s", bad)
		}
	}
}

// checkDocsHeaders проверяет заголовки файла страницы документации name.
func checkDocsHeaders(t *testing.T, name string, h http.Header, contentType string) {
	t.Helper()
	for header, want := range map[string]string{
		"Content-Type":            contentType,
		"Content-Security-Policy": docsCSP,
		"Cache-Control":           "no-cache",
		"X-Frame-Options":         "DENY",
		"X-Content-Type-Options":  "nosniff",
	} {
		if got := h.Get(header); got != want {
			t.Errorf("%s: %s = %q, want %q", name, header, got, want)
		}
	}
	if h.Get("ETag") == "" {
		t.Errorf("%s: no ETag", name)
	}
}

// TestDocsKeepsRouting проверяет, что маршруты документации не меняют
// остальной API: неизвестный файл под /api/docs/ и неизвестный адрес -
// 404 NOT_FOUND в JSON, /api/v1 без ключа - 401, другой метод - 405, а
// файлы вне таблицы docsSources (лицензия, обход каталога) не отдаются.
func TestDocsKeepsRouting(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	for _, target := range []string{"/api/docs/missing.js", "/api/docs/LICENSE", "/api/docs/swagger/init.js", "/api/docs/..%2fopenapi.yaml", "/api/nope", "/api/v1/nope"} {
		rec := do(t, h, http.MethodGet, target, keyViewer, "", "")
		if rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeNotFound {
			t.Errorf("%s: status = %d, body %q, want 404 NOT_FOUND", target, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Content-Security-Policy"); got != apiCSP {
			t.Errorf("%s: CSP = %q, want apiCSP", target, got)
		}
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/me", "", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("/api/v1/me without key: status = %d, want 401", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/openapi.yaml", "", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /api/openapi.yaml: status = %d, want 405", rec.Code)
	}
}
