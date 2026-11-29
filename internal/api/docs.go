package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	contract "transitlab/api"
)

// docsCSP - политика безопасности содержимого страницы Swagger UI
// (/api/docs/): скрипты, стили, запросы и шрифты только с того же адреса,
// без встроенных скриптов и элементов style (инициализация - отдельный
// файл init.js), изображения ещё data: (значки в стилях Swagger UI), без
// встраивания в чужие фреймы, без плагинов и без смены базового адреса.
// Запросы «Try it out» идут только на тот же адрес, поэтому внедрённый
// скрипт не может отправить введённый ключ на чужой хост запросом.
const docsCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; " +
	"font-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// openAPIContentType - тип содержимого контракта по RFC 9512.
const openAPIContentType = "application/yaml"

// docsFile - встроенный файл, который API отдаёт без ключа: содержимое,
// тип содержимого и ETag (начало SHA-256 содержимого).
type docsFile struct {
	data        []byte
	contentType string
	etag        string
}

// docsSources сопоставляет имя файла под /api/docs/ (пустое имя -
// сама страница) пути во встроенных файлах contract.Files и типу
// содержимого. Других файлов под /api/docs/ нет: имя из запроса только
// ищется в этой таблице и не становится путём в файловой системе.
var docsSources = map[string][2]string{
	"":                     {"swagger/index.html", "text/html; charset=utf-8"},
	"index.html":           {"swagger/index.html", "text/html; charset=utf-8"},
	"init.js":              {"swagger/init.js", "text/javascript; charset=utf-8"},
	"index.css":            {"third_party/swagger-ui/index.css", "text/css; charset=utf-8"},
	"swagger-ui.css":       {"third_party/swagger-ui/swagger-ui.css", "text/css; charset=utf-8"},
	"swagger-ui-bundle.js": {"third_party/swagger-ui/swagger-ui-bundle.js", "text/javascript; charset=utf-8"},
	"favicon-32x32.png":    {"third_party/swagger-ui/favicon-32x32.png", "image/png"},
	"favicon-16x16.png":    {"third_party/swagger-ui/favicon-16x16.png", "image/png"},
}

// openAPIFile и docsFiles - контракт и файлы страницы документации,
// прочитанные из contract.Files при запуске программы.
var (
	openAPIFile = mustDocsFile("openapi.yaml", openAPIContentType)
	docsFiles   = loadDocsFiles()
)

// mustDocsFile читает встроенный файл name и считает его ETag. Файл
// встраивается при сборке, поэтому его отсутствие - ошибка сборки, и
// функция паникует.
func mustDocsFile(name, contentType string) docsFile {
	data, err := contract.Files.ReadFile(name)
	if err != nil {
		panic(fmt.Sprintf("api: embedded file %s: %v", name, err))
	}
	sum := sha256.Sum256(data)
	return docsFile{data: data, contentType: contentType, etag: `"` + hex.EncodeToString(sum[:16]) + `"`}
}

// loadDocsFiles читает все файлы таблицы docsSources.
func loadDocsFiles() map[string]docsFile {
	out := make(map[string]docsFile, len(docsSources))
	for name, src := range docsSources {
		out[name] = mustDocsFile(src[0], src[1])
	}
	return out
}

// serveDocsFile отдаёт встроенный файл f с Cache-Control: no-cache и
// ETag: браузер проверяет актуальность при каждом открытии и получает 304
// без тела, если файл не изменился. Поддерживаются HEAD и Range
// (http.ServeContent).
func serveDocsFile(w http.ResponseWriter, r *http.Request, name string, f docsFile) {
	h := w.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", f.etag)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.data))
}

// handleOpenAPI отдаёт контракт API api/openapi.yaml без ключа доступа:
// контракт описывает только адреса и схемы и не содержит данных
// арендаторов. Заголовки безопасности API (apiCSP) остаются: это данные,
// а не страница.
func (s *server) handleOpenAPI(w http.ResponseWriter, r *http.Request) {
	serveDocsFile(w, r, "openapi.yaml", openAPIFile)
}

// handleDocsRedirect перенаправляет /api/docs на /api/docs/, чтобы
// относительные адреса файлов страницы указывали внутрь каталога.
func (s *server) handleDocsRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/api/docs/", http.StatusMovedPermanently)
}

// handleDocs отдаёт страницу Swagger UI и её файлы без ключа доступа с
// политикой docsCSP; ключ для запросов «Try it out» пользователь вводит
// кнопкой Authorize, и он уходит только в заголовке X-API-Key запросов
// к тому же адресу. Неизвестный файл - 404 NOT_FOUND, как у остальных
// адресов API.
func (s *server) handleDocs(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "*")
	f, ok := docsFiles[name]
	if !ok {
		writeError(w, http.StatusNotFound, CodeNotFound, "такого адреса в API нет")
		return
	}
	w.Header().Set("Content-Security-Policy", docsCSP)
	if name == "" {
		name = "index.html"
	}
	serveDocsFile(w, r, name, f)
}
