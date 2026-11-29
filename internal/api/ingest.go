package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"transitlab/internal/ports"
)

// Форматы сырых сообщений, передаваемых ядру (см. ports.RawMessage):
// объект формата точки, строка CSV профиля CTRL-RZV вместе с заголовком и
// посещение остановки по Bluetooth-маяку {device_id, beacon_id,
// event_time}.
const (
	FormatPointJSON  = "point-json"
	FormatCtrlCSVRow = "ctrl-csv-row"
	FormatBeaconJSON = "beacon-json"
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
// точки или посещения маяка, NDJSON или CSV профиля CTRL-RZV с заголовком.
// Арендатор берётся из ключа, source_id - из параметра запроса или из
// ключа. Параметр format (point-json или beacon-json) задаёт формат всех
// записей JSON; без него запись с полем beacon_id - посещение маяка, иначе
// точка. Структурно некорректное тело отклоняется целиком (400, 413, 415)
// до вызова ядра; проверку полей выполняет ядро. Запись устройства, не
// зарегистрированного за источником ключа (Key.Devices), отклоняет всю
// пачку до вызова ядра: 403 DEVICE_FORBIDDEN с номером записи и запись
// отказа в журнале аудита. Успешный приём - 202 с ports.IngestResult;
// запись больше предела транспорта (ports.ErrRecordTooLarge, режим
// брокера) - 413 RECORD_TOO_LARGE без повтора; иная ошибка ядра - 503
// INGEST_UNAVAILABLE с Retry-After, пачка не принята. Приём ключом
// инженера - загрузка истории: сообщения идут по каналу
// ports.ChannelHistory (история не двигает live-положение, не закрывает
// потерю связи и не снимает признак Stale, telemetry-05), а загрузка
// записывается в журнал аудита (источник и итог приёма); ключ источника
// передаёт живой поток (канал не задан). До чтения тела занимается место в счётчиках пачек в
// обработке (Options.MaxIngestPerKey и MaxIngest; сверх них - 429
// RATE_LIMITED или 503 INGEST_UNAVAILABLE с Retry-After), после чтения ключ
// расходует по маркеру частоты за каждые полные 64 КиБ тела; пачка больше
// maxBeaconRecords посещений маяков - 413 TOO_MANY_RECORDS.
func (s *server) handleIngest(w http.ResponseWriter, r *http.Request) {
	k, _ := keyFrom(r.Context())
	sourceID, rerr := resolveSource(k, r.URL.Query().Get("source_id"))
	if rerr != nil {
		if rerr.code == CodeSourceForbidden {
			s.denied(r, k, "key is bound to source "+k.SourceID)
		}
		writeRequestError(w, rerr)
		return
	}
	forced := r.URL.Query().Get("format")
	if forced != "" && forced != FormatPointJSON && forced != FormatBeaconJSON {
		writeError(w, http.StatusBadRequest, CodeInvalidParameter, "format: point-json или beacon-json")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeError(w, http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type: application/json, application/x-ndjson или text/csv")
		return
	}
	release, scope := s.ingests.acquire(k.TenantID, keySlot(k))
	if release == nil {
		writeBusy(w, scope, CodeIngestUnavailable, "пачек телематики")
		return
	}
	defer release()
	counted := &countingReader{r: http.MaxBytesReader(w, r.Body, s.opts.MaxBodyBytes)}
	defer s.chargeBody(r, counted)
	body := io.Reader(counted)
	var payloads [][]byte
	format := FormatPointJSON
	lim := recordLimits{maxRecords: s.opts.MaxRecords, maxBytes: s.opts.MaxRecordBytes}
	switch media {
	case MediaJSON:
		payloads, rerr = readJSONArray(body, lim)
	case MediaNDJSON, "application/ndjson", "application/jsonl":
		payloads, rerr = readNDJSON(body, lim)
	case MediaCSV:
		if forced != "" {
			writeError(w, http.StatusBadRequest, CodeInvalidParameter, "параметр format применим только к телу JSON")
			return
		}
		format = FormatCtrlCSVRow
		payloads, rerr = readCtrlCSV(body, lim)
	default:
		writeError(w, http.StatusUnsupportedMediaType, CodeUnsupportedMedia, "Content-Type: application/json, application/x-ndjson или text/csv")
		return
	}
	if rerr != nil {
		writeRequestError(w, rerr)
		return
	}
	if len(payloads) == 0 {
		writeError(w, http.StatusBadRequest, CodeEmptyBatch, "в пачке нет записей")
		return
	}
	msgs := make([]ports.RawMessage, len(payloads))
	channel := ""
	if k.Role.canonical() == RoleEngineer {
		channel = ports.ChannelHistory
	}
	beacons := 0
	for i, p := range payloads {
		f := format
		if format == FormatPointJSON {
			f = jsonFormat(p, forced)
		}
		if f == FormatBeaconJSON {
			if beacons++; beacons > maxBeaconRecords {
				writeError(w, http.StatusRequestEntityTooLarge, CodeTooManyRecords, fmt.Sprintf("в пачке больше %d посещений маяков", maxBeaconRecords))
				return
			}
		}
		if device, ok := recordDevice(f, p); ok && !k.allowsDevice(device) {
			s.denied(r, k, "device is not registered to source "+sourceID)
			writeError(w, http.StatusForbidden, CodeDeviceForbidden, fmt.Sprintf("запись %d: устройство не зарегистрировано за источником %s этого ключа", i, sourceID))
			return
		}
		msgs[i] = ports.RawMessage{TenantID: k.TenantID, SourceID: sourceID, Format: f, Payload: p, Channel: channel}
	}
	res, err := s.engine.Ingest(r.Context(), msgs, s.opts.Now().UTC())
	if errors.Is(err, ports.ErrRecordTooLarge) {
		s.log.Warn("api: record over the transport limit", "tenant", k.TenantID, "source", sourceID, "records", len(msgs), "error", err)
		writeError(w, http.StatusRequestEntityTooLarge, CodeRecordTooLarge, strings.TrimPrefix(err.Error(), ports.ErrRecordTooLarge.Error()+": "))
		return
	}
	if err != nil {
		s.log.Error("api: ingest failed", "tenant", k.TenantID, "source", sourceID, "records", len(msgs), "error", err)
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, CodeIngestUnavailable, "пачка не принята, повторите позже")
		return
	}
	if res.LiveAdvanced == nil {
		res.LiveAdvanced = []string{}
	}
	if res.Revised == nil {
		res.Revised = []string{}
	}
	if k.Role.canonical() == RoleEngineer {
		a := actor(k)
		rec := ports.AuditRecord{TenantID: k.TenantID, Actor: a.ID, Role: a.Role, Action: ports.AuditHistoryReload, SourceID: sourceID, Revised: res.Revised, Detail: reloadDetail(media, len(msgs), res)}
		actx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), auditWriteTimeout)
		if _, err := s.engine.RecordAudit(actx, rec); err != nil {
			s.log.Error("api: audit of history reload failed", "tenant", k.TenantID, "source", sourceID, "error", err)
		}
		cancel()
	}
	writeJSON(w, http.StatusAccepted, res)
}

// auditWriteTimeout - срок записи аудита после принятого изменения: запись
// идёт с контекстом, который не отменяется вместе с запросом.
const auditWriteTimeout = 5 * time.Second

// countingReader считает байты, прочитанные из r.
type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// chargeBody списывает с ведра частоты ключа запроса по маркеру за каждые
// полные ingestTokenBytes прочитанного тела.
func (s *server) chargeBody(r *http.Request, body *countingReader) {
	if d, ok := digestFrom(r.Context()); ok {
		s.limits.charge(d, float64(body.n/ingestTokenBytes))
	}
}

// jsonFormat возвращает формат записи JSON p: forced, если задан, иначе
// beacon-json для объекта с полем beacon_id и point-json для остальных.
func jsonFormat(p []byte, forced string) string {
	if forced != "" {
		return forced
	}
	var probe struct {
		BeaconID json.RawMessage `json:"beacon_id"`
	}
	if json.Unmarshal(p, &probe) == nil && probe.BeaconID != nil {
		return FormatBeaconJSON
	}
	return FormatPointJSON
}

// recordDevice возвращает идентификатор устройства записи p формата
// format так же, как его прочитает ядро: vehicle_id точки point-json и
// device_id посещения beacon-json (разбор encoding/json, пробелы по краям
// отбрасываются), DeviceCode строки CSV профиля CTRL-RZV (последняя
// колонка с этим именем в заголовке, пробелы по краям отбрасываются).
// Второе значение false, если устройство прочитать нельзя: такую запись
// ядро отклоняет при разборе, поэтому она не может попасть в данные
// устройства.
func recordDevice(format string, p []byte) (string, bool) {
	switch format {
	case FormatPointJSON:
		var w struct {
			VehicleID string `json:"vehicle_id"`
		}
		if json.Unmarshal(p, &w) != nil {
			return "", false
		}
		d := strings.TrimSpace(w.VehicleID)
		return d, d != ""
	case FormatBeaconJSON:
		var w struct {
			DeviceID string `json:"device_id"`
		}
		if json.Unmarshal(p, &w) != nil {
			return "", false
		}
		d := strings.TrimSpace(w.DeviceID)
		return d, d != ""
	case FormatCtrlCSVRow:
		cr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(p, []byte("\ufeff"))))
		cr.TrimLeadingSpace = true
		cr.FieldsPerRecord = -1
		recs, err := cr.ReadAll()
		if err != nil || len(recs) != 2 {
			return "", false
		}
		col := -1
		for i, h := range recs[0] {
			if strings.TrimSpace(h) == "DeviceCode" {
				col = i
			}
		}
		if col < 0 || col >= len(recs[1]) {
			return "", false
		}
		d := strings.TrimSpace(recs[1][col])
		return d, d != ""
	}
	return "", false
}

// resolveSource выбирает source_id пачки: ключ, закреплённый за источником,
// разрешает только свой source_id (иначе 403 SOURCE_FORBIDDEN); ключ без
// источника требует корректный параметр source_id (иначе 400).
func resolveSource(k Key, query string) (string, *requestError) {
	switch {
	case k.SourceID != "" && query != "" && query != k.SourceID:
		return "", &requestError{status: http.StatusForbidden, code: CodeSourceForbidden, message: "ключ закреплён за другим source_id"}
	case k.SourceID != "":
		return k.SourceID, nil
	case query == "":
		return "", badRequest(CodeMissingSource, "для этого ключа нужен параметр source_id")
	case !validID(query):
		return "", badRequest(CodeInvalidParameter, "source_id: от 1 до 128 символов из [A-Za-z0-9._:-]")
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
		return &requestError{status: http.StatusRequestEntityTooLarge, code: CodePayloadTooLarge, message: fmt.Sprintf("тело запроса больше %d байт", mbe.Limit)}
	}
	return badRequest(code, message)
}

// tooManyRecords возвращает ошибку 413 TOO_MANY_RECORDS для лимита limit.
func tooManyRecords(limit int) *requestError {
	return &requestError{status: http.StatusRequestEntityTooLarge, code: CodeTooManyRecords, message: fmt.Sprintf("в пачке больше %d записей", limit)}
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
	return &requestError{status: http.StatusRequestEntityTooLarge, code: CodeRecordTooLarge, message: fmt.Sprintf("%s: запись размером %d байт больше предела %d байт", where, size, l.maxBytes)}
}

// pointPayload проверяет, что raw - JSON-объект, и возвращает его
// компактную копию; where описывает место записи для сообщения об ошибке.
func pointPayload(raw []byte, where string) ([]byte, *requestError) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, badRequest(CodeInvalidJSON, where+": ожидается JSON-объект")
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return nil, badRequest(CodeInvalidJSON, where+": некорректный JSON")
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
		return nil, bodyError(err, CodeInvalidJSON, "некорректный JSON: ожидается массив точек")
	}
	if d, ok := tok.(json.Delim); !ok || d != '[' {
		return nil, badRequest(CodeInvalidJSON, "ожидается JSON-массив точек")
	}
	var out [][]byte
	for dec.More() {
		if len(out) >= lim.maxRecords {
			return nil, tooManyRecords(lim.maxRecords)
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, bodyError(err, CodeInvalidJSON, fmt.Sprintf("элемент %d: некорректный JSON", len(out)))
		}
		where := fmt.Sprintf("элемент %d", len(out))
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
		return nil, bodyError(err, CodeInvalidJSON, "некорректный JSON: массив не закрыт")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, bodyError(err, CodeInvalidJSON, "некорректный JSON после массива")
		}
		return nil, badRequest(CodeInvalidJSON, "после массива есть лишние данные")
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
		where := fmt.Sprintf("строка %d", line)
		if rerr := lim.checkRecord(len(text), where); rerr != nil {
			return nil, rerr
		}
		if !json.Valid(text) {
			return nil, badRequest(CodeInvalidJSON, where+": некорректный JSON")
		}
		p, rerr := pointPayload(text, where)
		if rerr != nil {
			return nil, rerr
		}
		out = append(out, p)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, &requestError{status: http.StatusRequestEntityTooLarge, code: CodePayloadTooLarge, message: fmt.Sprintf("строка %d больше %d байт", line+1, maxLineBytes)}
		}
		return nil, bodyError(err, CodeInvalidJSON, "не удалось прочитать тело NDJSON")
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
		return nil, badRequest(CodeEmptyBatch, "тело CSV пустое")
	}
	if err != nil {
		return nil, bodyError(err, CodeInvalidCSV, "заголовок CSV: "+err.Error())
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
		return nil, badRequest(CodeMissingColumn, "в заголовке CSV нет колонок: "+strings.Join(missing, ", "))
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
		if rerr := lim.checkRecord(len(row), fmt.Sprintf("строка CSV %d", len(out)+1)); rerr != nil {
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
