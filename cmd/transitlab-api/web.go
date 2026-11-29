package main

import (
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"
)

// webCacheImmutable - заголовок Cache-Control для файлов каталога assets/:
// сборщик клиента добавляет хеш содержимого в их имена, поэтому файл с тем
// же именем не меняется.
const webCacheImmutable = "public, max-age=31536000, immutable"

// webCSP - политика безопасности содержимого веб-клиента: скрипты, стили и
// рабочие только с того же адреса (рабочий картографической библиотеки -
// файл assets/ или blob:), шрифты с того же адреса и встроенные сборщиком
// как data:, изображения и запросы ещё к тайлам OpenStreetMap, без
// встраивания страницы в чужие фреймы и без плагинов. Запросы (fetch,
// XMLHttpRequest, WebSocket) - только к тому же адресу и к тайлам:
// источник 'self' по CSP Level 3 разрешает и ws:/wss: того же хоста, а схемы
// ws: и wss: без хоста не указаны, потому что они разрешили бы WebSocket к
// любому хосту. Внедрённый скрипт не может загрузить код с другого адреса и
// отправить ключ API на чужой хост запросом или WebSocket; переход страницы
// на чужой адрес CSP не запрещает.
const webCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob: https://tile.openstreetmap.org; " +
	"connect-src 'self' https://tile.openstreetmap.org; worker-src 'self' blob:; font-src 'self' data:; object-src 'none'; " +
	"base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// webIOTimeout - предел времени чтения запроса и записи ответа файла
// клиента: медленный или зависший получатель не держит соединение и
// дескриптор файла дольше этого времени. Общий WriteTimeout сервера не
// используется, потому что он обрывал бы соединения WebSocket.
const webIOTimeout = 30 * time.Second

// webContentTypes - типы содержимого расширений, которых может не быть в
// таблице типов системы (например, в образе Alpine без /etc/mime.types).
var webContentTypes = map[string]string{
	".webmanifest": "application/manifest+json",
	".js":          "text/javascript; charset=utf-8",
	".css":         "text/css; charset=utf-8",
	".svg":         "image/svg+xml",
	".woff2":       "font/woff2",
	".map":         "application/json",
}

// openWeb открывает каталог собранного веб-клиента dir (результат npm run
// build в web/) только для чтения: пути вне каталога, в том числе по
// символическим ссылкам, недоступны. Пустой dir - клиент не обслуживается
// (nil без ошибки). Ошибка errConfig - каталог не открывается или в нём нет
// index.html.
func openWeb(dir string) (fs.FS, error) {
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: -web-dir %s: %v", errConfig, dir, err)
	}
	fsys := root.FS()
	info, err := fs.Stat(fsys, "index.html")
	if err != nil || !info.Mode().IsRegular() {
		root.Close()
		return nil, fmt.Errorf("%w: -web-dir %s: index.html not found (run npm run build in web/)", errConfig, dir)
	}
	return fsys, nil
}

// isAPIPath сообщает, относится ли путь запроса к API: проверки готовности
// /healthz и /readyz и всё под /api.
func isAPIPath(p string) bool {
	return p == "/healthz" || p == "/readyz" || p == "/api" || strings.HasPrefix(p, "/api/")
}

// withWeb возвращает обработчик, который передаёт запросы API в apiHandler, а
// остальные запросы GET и HEAD обслуживает файлами веб-клиента из fsys (nil -
// только apiHandler). Клиент использует маршрутизацию по фрагменту адреса
// (#/trips), поэтому подстановки index.html для неизвестных путей нет:
// отсутствующий файл и каталог - 404, другой метод - 405. index.html,
// sw.js и манифест отдаются с Cache-Control: no-cache (новая сборка
// подхватывается сразу), файлы assets/ - как неизменяемые. Каждый ответ
// клиента несёт Content-Security-Policy (webCSP) и X-Frame-Options: DENY, а
// чтение и запись ограничены webIOTimeout. Referrer-Policy
// strict-origin-when-cross-origin: сервер тайлов OpenStreetMap получает
// только адрес сайта (без пути и фрагмента) - без заголовка Referer он
// отвечает тайлами «Access blocked». Клиент и API работают с одного
// адреса, поэтому WebSocket проходит проверку Origin без настройки
// WSOriginPatterns.
func withWeb(apiHandler http.Handler, fsys fs.FS) http.Handler {
	if fsys == nil {
		return apiHandler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if isAPIPath(r.URL.Path) {
			apiHandler.ServeHTTP(w, r)
			return
		}
		rc := http.NewResponseController(w)
		deadline := time.Now().Add(webIOTimeout)
		_ = rc.SetReadDeadline(deadline)
		_ = rc.SetWriteDeadline(deadline)
		h := w.Header()
		h.Set("Content-Security-Policy", webCSP)
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		info, err := fs.Stat(fsys, name)
		if err != nil || !info.Mode().IsRegular() {
			http.NotFound(w, r)
			return
		}
		if strings.HasPrefix(name, "assets/") {
			h.Set("Cache-Control", webCacheImmutable)
		} else {
			h.Set("Cache-Control", "no-cache")
		}
		if ct, ok := webContentTypes[path.Ext(name)]; ok {
			h.Set("Content-Type", ct)
		}
		h.Set("X-Content-Type-Options", "nosniff")
		http.ServeFileFS(w, r, fsys, name)
	})
}
