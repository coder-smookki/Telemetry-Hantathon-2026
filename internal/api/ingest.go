package api

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"transitlab/internal/ports"
)

// Форматы сырых сообщений, передаваемых ядру (см. ports.RawMessage):
// объект формата точки и строка CSV профиля CTRL-RZV вместе с заголовком.
const (
	FormatPointJSON  = "point-json"
	FormatCtrlCSVRow = "ctrl-csv-row"
)

// Типы содержимого тела POST /api/v1/telemetry.
const (
	MediaJSON   = "application/json"
	MediaNDJSON = "application/x-ndjson"
	MediaCSV    = "text/csv"
)

// maxLineBytes - предельная длина одной строки NDJSON в байтах.
const maxLineBytes = 1 << 20

// ctrlColumns - обязательные колонки заголовка CSV профиля CTRL-RZV.
var ctrlColumns = []string{"DeviceCode", "Longitude", "Latitude", "Speed", "Course", "DeviceTime"}

// handleIngest принимает пачку телематики: JSON-массив объектов формата
// точки, NDJSON или CSV профиля CTRL-RZV с заголовком. Арендатор берётся из
// ключа, source_id - из параметра запроса или из ключа. Структурно
// некорректное тело отклоняется целиком (400, 413, 415) до вызова ядра;
// проверку полей выполняет ядро. Успешный приём - 202 с ports.IngestResult;
// ошибка ядра - 503 INGEST_UNAVAILABLE с Retry-After, пачка не принята.
func (s *server) handleIngest(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	sourceID, rerr := resolveSource(k, r.URL.Query().Get("source_id"))
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type must be application/json, application/x-ndjson or text/csv")
		return
	}
	body := http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes)
	var payloads [][]byte
	format := FormatPointJSON
	lim := recordLimits{maxRecords: s.opts.MaxRecords, maxBytes: s.opts.MaxRecordBytes}
	switch media {
	case MediaJSON:
		payloads, rerr = readJSONArray(body, lim)
	case MediaNDJSON, "application/ndjson", "application/jsonl":
		payloads, rerr = readNDJSON(body, lim)
	case MediaCSV:
		format = FormatCtrlCSVRow
		payloads, rerr = readCtrlCSV(body, lim)
	default:
		writeError(w, http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type must be application/json, application/x-ndjson or text/csv")
		return
	}
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	if len(payloads) == 0 {
		writeError(w, http.StatusBadRequest, CodeEmptyBatch, "batch contains no records")
		return
	}
	msgs := make([]ports.RawMessage, len(payloads))
	for i, p := range payloads {
		msgs[i] = ports.RawMessage{TenantID: k.TenantID, SourceID: sourceID, Format: format, Payload: p}
	}
	res, err := s.engine.Ingest(r.Context(), msgs, s.opts.Now().UTC())
	if err != nil {
		s.log.Error("api: ingest failed", "tenant", k.TenantID, "source", sourceID, "records", len(msgs), "error", err)
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, CodeIngestUnavailable, "batch was not accepted, retry later")
		return
	}
	if res.LiveAdvanced == nil {
		res.LiveAdvanced = []string{}
	}
	if res.Revised == nil {
		res.Revised = []string{}
	}
	writeJSON(w, http.StatusAccepted, res)
}

// resolveSource выбирает source_id пачки: ключ, закреплённый за источником,
// разрешает только свой source_id (иначе 403 SOURCE_FORBIDDEN); ключ без
// источника требует корректный параметр source_id (иначе 400).
func resolveSource(k Key, query string) (string, *requestError) {
	switch {
	case k.SourceID != "" && query != "" && query != k.SourceID:
		return "", &requestError{status: http.StatusForbidden, code: CodeSourceForbidden, message: "API key is bound to another source_id"}
	case k.SourceID != "":
		return k.SourceID, nil
	case query == "":
		return "", badRequest(CodeMissingSource, "source_id query parameter is required for this API key")
	case !validID(query):
		return "", badRequest(CodeInvalidParameter, "source_id must be 1-128 characters of [A-Za-z0-9._:-]")
	}
	return query, nil
}

// validID сообщает, является ли s допустимым идентификатором: от 1 до 128
// символов из латинских букв, цифр и знаков . _ : -.
func validID(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == ':' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// bodyError переводит ошибку чтения тела в ошибку запроса: превышение
// MaxBodyBytes - 413 PAYLOAD_TOO_LARGE, прочие ошибки - 400 с кодом code и
// сообщением message.
func bodyError(err error, code, message string) *requestError {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		return &requestError{status: http.StatusRequestEntityTooLarge, code: CodePayloadTooLarge, message: fmt.Sprintf("request body exceeds %d bytes", mbe.Limit)}
	}
	return badRequest(code, message)
}

// tooManyRecords возвращает ошибку 413 TOO_MANY_RECORDS для лимита limit.
func tooManyRecords(limit int) *requestError {
	return &requestError{status: http.StatusRequestEntityTooLarge, code: CodeTooManyRecords, message: fmt.Sprintf("batch exceeds %d records", limit)}
}

// recordLimits - пределы пачки телематики: число записей и размер одной
// записи в байтах.
type recordLimits struct {
	maxRecords int
	maxBytes   int
}

// checkRecord возвращает ошибку 413 RECORD_TOO_LARGE, если запись размером
// size байт в месте where больше предела.
func (l recordLimits) checkRecord(size int, where string) *requestError {
	if size <= l.maxBytes {
		return nil
	}
	return &requestError{status: http.StatusRequestEntityTooLarge, code: CodeRecordTooLarge, message: fmt.Sprintf("%s: record of %d bytes exceeds %d bytes", where, size, l.maxBytes)}
}

// pointPayload проверяет, что raw - JSON-объект, и возвращает его
// компактную копию; where описывает место записи для сообщения об ошибке.
func pointPayload(raw []byte, where string) ([]byte, *requestError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, badRequest(CodeInvalidJSON, where+": expected a JSON object")
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return nil, badRequest(CodeInvalidJSON, where+": invalid JSON")
	}
	return buf.Bytes(), nil
}

// readJSONArray читает JSON-массив объектов формата точки не длиннее
// lim.maxRecords и возвращает компактные копии элементов в исходном
// порядке. Ошибки: не массив, элемент не объект, синтаксическая ошибка,
// данные после массива - 400 INVALID_JSON; превышение лимитов, в том числе
// размера элемента, - 413.
func readJSONArray(body io.Reader, lim recordLimits) ([][]byte, *requestError) {
	dec := json.NewDecoder(body)
	tok, err := dec.Token()
	if err != nil {
		return nil, bodyError(err, CodeInvalidJSON, "invalid JSON: expected an array of points")
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, badRequest(CodeInvalidJSON, "expected a JSON array of points")
	}
	var out [][]byte
	for dec.More() {
		if len(out) >= lim.maxRecords {
			return nil, tooManyRecords(lim.maxRecords)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, bodyError(err, CodeInvalidJSON, fmt.Sprintf("element %d: invalid JSON", len(out)))
		}
		where := fmt.Sprintf("element %d", len(out))
		if rerr := lim.checkRecord(len(raw), where); rerr != nil {
			return nil, rerr
		}
		p, rerr := pointPayload(raw, where)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, p)
	}
	if _, err := dec.Token(); err != nil {
		return nil, bodyError(err, CodeInvalidJSON, "invalid JSON: unterminated array")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, bodyError(err, CodeInvalidJSON, "invalid JSON after the array")
		}
		return nil, badRequest(CodeInvalidJSON, "unexpected data after the array")
	}
	return out, nil
}

// readNDJSON читает NDJSON: по одному объекту формата точки в строке,
// пустые строки пропускаются. Ошибки: строка не JSON-объект - 400
// INVALID_JSON с номером строки; строка длиннее maxLineBytes или
// lim.maxBytes и превышение числа записей - 413.
func readNDJSON(body io.Reader, lim recordLimits) ([][]byte, *requestError) {
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64<<10), maxLineBytes)
	var out [][]byte
	line := 0
	for sc.Scan() {
		line++
		text := bytes.TrimSpace(sc.Bytes())
		if len(text) == 0 {
			continue
		}
		if len(out) >= lim.maxRecords {
			return nil, tooManyRecords(lim.maxRecords)
		}
		where := fmt.Sprintf("line %d", line)
		if rerr := lim.checkRecord(len(text), where); rerr != nil {
			return nil, rerr
		}
		if !json.Valid(text) {
			return nil, badRequest(CodeInvalidJSON, where+": invalid JSON")
		}
		p, rerr := pointPayload(text, where)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, p)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, &requestError{status: http.StatusRequestEntityTooLarge, code: CodePayloadTooLarge, message: fmt.Sprintf("line %d exceeds %d bytes", line+1, maxLineBytes)}
		}
		return nil, bodyError(err, CodeInvalidJSON, "failed to read NDJSON body")
	}
	return out, nil
}

// readCtrlCSV читает CSV профиля CTRL-RZV: заголовок с колонками
// ctrlColumns (BOM допускается) и строки данных. Каждая строка
// возвращается вместе с заголовком в виде двухстрочного CSV, чтобы ядро
// разбирало её тем же разборщиком, что и файл. Ошибки: нет заголовка или
// колонки - 400 CSV_MISSING_COLUMN / EMPTY_BATCH, нарушение структуры CSV -
// 400 INVALID_CSV с номером строки, превышение лимитов, в том числе
// размера строки данных, - 413.
func readCtrlCSV(body io.Reader, lim recordLimits) ([][]byte, *requestError) {
	br := bufio.NewReader(body)
	if bom, err := br.Peek(3); err == nil && bytes.Equal(bom, []byte("\xef\xbb\xbf")) {
		_, _ = br.Discard(3)
	}
	cr := csv.NewReader(br)
	header, err := cr.Read()
	if errors.Is(err, io.EOF) {
		return nil, badRequest(CodeEmptyBatch, "CSV body is empty")
	}
	if err != nil {
		return nil, bodyError(err, CodeInvalidCSV, "CSV header: "+err.Error())
	}
	present := make(map[string]bool, len(header))
	for i, h := range header {
		header[i] = strings.TrimSpace(h)
		present[header[i]] = true
	}
	var missing []string
	for _, c := range ctrlColumns {
		if !present[c] {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		return nil, badRequest(CodeMissingColumn, "CSV header lacks columns: "+strings.Join(missing, ", "))
	}
	headerLine := encodeCSVRecord(header)
	var out [][]byte
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, bodyError(err, CodeInvalidCSV, "CSV: "+err.Error())
		}
		if len(out) >= lim.maxRecords {
			return nil, tooManyRecords(lim.maxRecords)
		}
		row := encodeCSVRecord(rec)
		if rerr := lim.checkRecord(len(row), fmt.Sprintf("row %d", len(out)+1)); rerr != nil {
			return nil, rerr
		}
		payload := make([]byte, 0, len(headerLine)+len(row))
		payload = append(append(payload, headerLine...), row...)
		out = append(out, payload)
	}
	return out, nil
}

// encodeCSVRecord кодирует одну запись CSV со стандартным экранированием и
// завершающим переводом строки.
func encodeCSVRecord(rec []string) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(rec)
	w.Flush()
	return buf.Bytes()
}
