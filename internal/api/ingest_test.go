package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"transitlab/internal/ports"
)

// TestIngestFormats проверяет приём JSON-массива, NDJSON и CSV CTRL-RZV:
// 202 с IngestResult, арендатор из ключа, source_id из параметра или ключа,
// формат и полезная нагрузка каждого сообщения, время приёма из часов API.
func TestIngestFormats(t *testing.T) {
	csvBody := "\ufeff\"DeviceCode\",\"Longitude\",\"Latitude\",\"Speed\",\"Course\",\"DeviceTime\"\n" +
		"\"D1\",\"60.1\",\"61.2\",\"30\",\"90\",\"2025-01-01 10:00:00\"\n" +
		"\n" +
		"\"D1\",\"60.2\",\"61.3\",\"31\",\"91\",\"2025-01-01 10:00:15\"\n"
	cases := []struct {
		name        string
		key         string
		query       string
		contentType string
		body        string
		wantSource  string
		wantFormat  string
		wantPayload []string
	}{
		{
			name: "json array", key: keyEngineer, query: "?source_id=gw-1", contentType: "application/json; charset=utf-8",
			body:       `[ {"vehicle_id": "D1", "timestamp": "2025-01-01T10:00:00Z", "latitude": 61.2, "longitude": 60.1}, {"vehicle_id":"D2"} ]`,
			wantSource: "gw-1", wantFormat: FormatPointJSON,
			wantPayload: []string{`{"vehicle_id":"D1","timestamp":"2025-01-01T10:00:00Z","latitude":61.2,"longitude":60.1}`, `{"vehicle_id":"D2"}`},
		},
		{
			name: "ndjson bound source", key: keyIngestSrc, contentType: MediaNDJSON,
			body:       "{\"vehicle_id\":\"D1\"}\n\n  {\"vehicle_id\":\"D2\", \"source_seq\": 7}\r\n",
			wantSource: "src-1", wantFormat: FormatPointJSON,
			wantPayload: []string{`{"vehicle_id":"D1"}`, `{"vehicle_id":"D2","source_seq":7}`},
		},
		{
			name: "ctrl csv by engineer", key: keyEngineer, query: "?source_id=ctrl-rzv", contentType: "text/csv",
			body: csvBody, wantSource: "ctrl-rzv", wantFormat: FormatCtrlCSVRow,
			wantPayload: []string{
				"DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\nD1,60.1,61.2,30,90,2025-01-01 10:00:00\n",
				"DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\nD1,60.2,61.3,31,91,2025-01-01 10:00:15\n",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eng := newFakeEngine()
			eng.result = ports.IngestResult{Accepted: len(c.wantPayload), LiveAdvanced: []string{"D1"}}
			h := newTestAPI(t, eng, nil)
			rec := do(t, h, http.MethodPost, "/api/v1/telemetry"+c.query, c.key, c.contentType, c.body)
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			var res ports.IngestResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			want := ports.IngestResult{Accepted: len(c.wantPayload), LiveAdvanced: []string{"D1"}, Revised: []string{}}
			if diff := cmp.Diff(want, res); diff != "" {
				t.Fatalf("result mismatch (-want +got):\n%s", diff)
			}
			if len(eng.ingested) != 1 {
				t.Fatalf("ingest calls = %d", len(eng.ingested))
			}
			if !eng.received[0].Equal(testNow) {
				t.Fatalf("receivedAt = %v", eng.received[0])
			}
			var got []string
			for _, m := range eng.ingested[0] {
				if m.TenantID != "t1" || m.SourceID != c.wantSource || m.Format != c.wantFormat {
					t.Fatalf("message envelope = %+v", m)
				}
				got = append(got, string(m.Payload))
			}
			if diff := cmp.Diff(c.wantPayload, got); diff != "" {
				t.Fatalf("payload mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// TestIngestRejects проверяет отклонение структурно некорректных запросов
// до вызова ядра: статус и код ошибки.
func TestIngestRejects(t *testing.T) {
	header := "DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\n"
	cases := []struct {
		name        string
		key         string
		query       string
		contentType string
		body        string
		wantStatus  int
		wantCode    string
	}{
		{"syntax", keyEngineer, "?source_id=s", MediaJSON, `[{"vehicle_id":}]`, 400, CodeInvalidJSON},
		{"not array", keyEngineer, "?source_id=s", MediaJSON, `{"vehicle_id":"D1"}`, 400, CodeInvalidJSON},
		{"element not object", keyEngineer, "?source_id=s", MediaJSON, `[{"vehicle_id":"D1"}, 5]`, 400, CodeInvalidJSON},
		{"unterminated", keyEngineer, "?source_id=s", MediaJSON, `[{"vehicle_id":"D1"}`, 400, CodeInvalidJSON},
		{"trailing data", keyEngineer, "?source_id=s", MediaJSON, `[{"vehicle_id":"D1"}] [1]`, 400, CodeInvalidJSON},
		{"empty array", keyEngineer, "?source_id=s", MediaJSON, `[]`, 400, CodeEmptyBatch},
		{"empty body", keyEngineer, "?source_id=s", MediaJSON, ``, 400, CodeInvalidJSON},
		{"ndjson bad line", keyEngineer, "?source_id=s", MediaNDJSON, "{\"a\":1}\n{oops\n", 400, CodeInvalidJSON},
		{"ndjson array line", keyEngineer, "?source_id=s", MediaNDJSON, "[1,2]\n", 400, CodeInvalidJSON},
		{"csv missing column", keyEngineer, "?source_id=s", MediaCSV, "DeviceCode,Longitude,Latitude\nD1,1,2\n", 400, CodeMissingColumn},
		{"csv field count", keyEngineer, "?source_id=s", MediaCSV, header + "D1,1,2\n", 400, CodeInvalidCSV},
		{"csv bare quote", keyEngineer, "?source_id=s", MediaCSV, header + "D1,1,2,3,4,\"x\"y\n", 400, CodeInvalidCSV},
		{"csv empty", keyEngineer, "?source_id=s", MediaCSV, "", 400, CodeEmptyBatch},
		{"csv header only", keyEngineer, "?source_id=s", MediaCSV, header, 400, CodeEmptyBatch},
		{"no content type", keyEngineer, "?source_id=s", "", `[]`, 415, CodeUnsupportedMedia},
		{"xml", keyEngineer, "?source_id=s", "application/xml", `<a/>`, 415, CodeUnsupportedMedia},
		{"missing source", keyEngineer, "", MediaJSON, `[{"vehicle_id":"D1"}]`, 400, CodeMissingSource},
		{"invalid source", keyEngineer, "?source_id=a%20b", MediaJSON, `[{"vehicle_id":"D1"}]`, 400, CodeInvalidParameter},
		{"foreign source", keyIngestSrc, "?source_id=other", MediaJSON, `[{"vehicle_id":"D1"}]`, 403, CodeSourceForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eng := newFakeEngine()
			h := newTestAPI(t, eng, nil)
			rec := do(t, h, http.MethodPost, "/api/v1/telemetry"+c.query, c.key, c.contentType, c.body)
			if rec.Code != c.wantStatus {
				t.Fatalf("status = %d, want %d: %s", rec.Code, c.wantStatus, rec.Body)
			}
			if got := decodeError(t, rec.Body.Bytes()).Code; got != c.wantCode {
				t.Fatalf("code = %s, want %s", got, c.wantCode)
			}
			if len(eng.ingested) != 0 {
				t.Fatalf("engine was called for a rejected request")
			}
		})
	}
}

// TestIngestLimits проверяет лимиты размера тела, числа записей и длины
// строки NDJSON (413) и отсутствие вызова ядра.
func TestIngestLimits(t *testing.T) {
	point := `{"vehicle_id":"D1","timestamp":"2025-01-01T10:00:00Z"}`
	big := "[" + strings.Repeat(point+",", 200) + point + "]"
	cases := []struct {
		name        string
		mutate      func(*Options)
		contentType string
		body        string
		wantCode    string
	}{
		{"body size json", func(o *Options) { o.MaxBodyBytes = 1024 }, MediaJSON, big, CodePayloadTooLarge},
		{"body size csv", func(o *Options) { o.MaxBodyBytes = 64 }, MediaCSV, "DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\n" + strings.Repeat("D1,1,2,3,4,2025-01-01 10:00:00\n", 10), CodePayloadTooLarge},
		{"records json", func(o *Options) { o.MaxRecords = 3 }, MediaJSON, "[" + strings.Repeat(point+",", 3) + point + "]", CodeTooManyRecords},
		{"records ndjson", func(o *Options) { o.MaxRecords = 1 }, MediaNDJSON, point + "\n" + point + "\n", CodeTooManyRecords},
		{"ndjson line", nil, MediaNDJSON, `{"x":"` + strings.Repeat("a", maxLineBytes) + `"}`, CodePayloadTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			eng := newFakeEngine()
			h := newTestAPI(t, eng, c.mutate)
			rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=s", keyEngineer, c.contentType, c.body)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			if got := decodeError(t, rec.Body.Bytes()).Code; got != c.wantCode {
				t.Fatalf("code = %s, want %s", got, c.wantCode)
			}
			if len(eng.ingested) != 0 {
				t.Fatalf("engine was called for a rejected request")
			}
		})
	}
}

// TestIngestEngineFailure проверяет ответ 503 с Retry-After, если ядро не
// приняло пачку.
func TestIngestEngineFailure(t *testing.T) {
	eng := newFakeEngine()
	eng.ingestErr = errors.New("ledger unavailable")
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=s", keyEngineer, MediaJSON, `[{"vehicle_id":"D1"}]`)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("status = %d headers = %v", rec.Code, rec.Header())
	}
	e := decodeError(t, rec.Body.Bytes())
	if e.Code != CodeIngestUnavailable || strings.Contains(e.Message, "ledger") {
		t.Fatalf("error = %+v", e)
	}
}

// TestIngestRecordTooLarge проверяет предел размера одной записи: элемент
// JSON-массива, строка NDJSON и строка CSV больше MaxRecordBytes дают 413
// RECORD_TOO_LARGE с номером записи до вызова ядра, а не 503 для всей пачки
// на каждом повторе; записи у предела принимаются.
func TestIngestRecordTooLarge(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, func(o *Options) { o.MaxRecordBytes = 256 })
	pad := strings.Repeat("x", 300)
	small := `{"vehicle_id":"D1","timestamp":"2025-01-01T10:00:00Z","latitude":61.2,"longitude":60.1}`
	big := `{"vehicle_id":"D1","timestamp":"2025-01-01T10:00:00Z","note":"` + pad + `"}`
	csvHead := "\"DeviceCode\",\"Longitude\",\"Latitude\",\"Speed\",\"Course\",\"DeviceTime\"\n"
	cases := []struct {
		name, media, body, where string
	}{
		{"json element", MediaJSON, "[" + small + "," + big + "]", "элемент 1"},
		{"ndjson line", MediaNDJSON, small + "\n" + big + "\n", "строка 2"},
		{"csv row", MediaCSV, csvHead + "\"D1\",\"60.1\",\"61.2\",\"30\",\"90\",\"" + pad + "\"\n", "строка CSV 1"},
	}
	for _, c := range cases {
		rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=gw-1", keyEngineer, c.media, c.body)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status %d: %s", c.name, rec.Code, rec.Body)
		}
		if e := decodeError(t, rec.Body.Bytes()); e.Code != CodeRecordTooLarge || !strings.Contains(e.Message, c.where) {
			t.Fatalf("%s: error %+v, want RECORD_TOO_LARGE at %s", c.name, e, c.where)
		}
	}
	if len(eng.ingested) != 0 {
		t.Fatalf("oversize batches reached the engine: %d", len(eng.ingested))
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=gw-1", keyEngineer, MediaJSON, "["+small+"]"); rec.Code != http.StatusAccepted {
		t.Fatalf("record under the limit: status %d: %s", rec.Code, rec.Body)
	}
}
