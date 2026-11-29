// Package api хранит контракт HTTP API Transit Lab (openapi.yaml) и файлы
// страницы Swagger UI, встроенные в программу при сборке: обработчик API
// отдаёт их из памяти, без чтения файловой системы.
package api

import "embed"

// Files - встроенные файлы: openapi.yaml (контракт OpenAPI 3.1), swagger/
// (собственные index.html и init.js страницы документации) и
// third_party/swagger-ui/ (файлы выпуска swagger-ui-dist 5.36.0 без
// изменений, с лицензией LICENSE и NOTICE).
//
//go:embed openapi.yaml swagger third_party/swagger-ui
var Files embed.FS
