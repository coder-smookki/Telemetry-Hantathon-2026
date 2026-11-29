package api

import (
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"gopkg.in/yaml.v3"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// openAPIPath - путь к описанию API относительно каталога пакета.
const openAPIPath = "../../api/openapi.yaml"

// openAPIDoc - часть документа OpenAPI, проверяемая тестом.
type openAPIDoc struct {
	OpenAPI    string                               `yaml:"openapi"`
	Paths      map[string]map[string]map[string]any `yaml:"paths"`
	Components struct {
		SecuritySchemes map[string]any `yaml:"securitySchemes"`
		Schemas         map[string]struct {
			Properties map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"properties"`
		} `yaml:"schemas"`
	} `yaml:"components"`
}

// docsRoutes - маршруты самого контракта и страницы Swagger UI: это не
// операции API, и в openapi.yaml они не описываются.
var docsRoutes = map[string]bool{"/api/openapi.yaml": true, "/api/docs": true, "/api/docs/*": true}

// pathParam заменяет имена параметров пути на {} для сравнения маршрутов.
var pathParam = regexp.MustCompile(`\{[^}]+\}`)

// TestOpenAPICoversRoutes проверяет, что api/openapi.yaml - документ
// OpenAPI 3.1, описывает ровно маршруты обработчика с теми же методами,
// схему безопасности X-API-Key, все коды ошибок пакета, все типы событий
// контроля domain и исходы записей очереди разбора.
func TestOpenAPICoversRoutes(t *testing.T) {
	raw, err := os.ReadFile(openAPIPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPIDoc
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("openapi.yaml is not valid YAML: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.1.") {
		t.Fatalf("openapi = %q, want 3.1.x", doc.OpenAPI)
	}
	documented := map[string]bool{}
	for path, ops := range doc.Paths {
		for method := range ops {
			if method == "parameters" {
				continue
			}
			documented[strings.ToUpper(method)+" "+pathParam.ReplaceAllString(path, "{}")] = true
		}
	}
	routes := map[string]bool{}
	h := newServer(newFakeEngine(), Options{}).routes()
	err = chi.Walk(h.(chi.Routes), func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if docsRoutes[route] {
			return nil
		}
		routes[method+" "+pathParam.ReplaceAllString(strings.TrimSuffix(route, "/"), "{}")] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for r := range routes {
		if !documented[r] {
			t.Errorf("route %s is not documented", r)
		}
	}
	for d := range documented {
		if !routes[d] {
			t.Errorf("documented operation %s has no route", d)
		}
	}
	if _, ok := doc.Components.SecuritySchemes["ApiKeyHeader"]; !ok {
		t.Error("security scheme ApiKeyHeader is missing")
	}
	codes := []string{
		CodeUnauthenticated, CodeForbidden, CodeSourceForbidden, CodeDeviceForbidden, CodeOriginForbidden, CodeRateLimited, CodeNotFound, CodeTripNotFound,
		CodeTripNotEvaluated, CodeDecisionNotFound, CodeZoneNotFound, CodeVehicleNotFound, CodeMethodNotAllowed, CodeInvalidJSON, CodeInvalidCSV, CodeMissingColumn,
		CodeEmptyBatch, CodeMissingSource, CodeInvalidParameter, CodeInvalidCursor, CodePayloadTooLarge,
		CodeTooManyRecords, CodeRecordTooLarge, CodeUnsupportedMedia, CodeTimeout, CodeIngestUnavailable, CodeStreamUnavailable, CodeNotSupported,
		CodeNotReady, CodeInternal, CodeRevisionChanged, CodeIdempotencyReused, CodeRecomputeWindowClose, CodeReasonRequired,
		CodePatternNotFound, CodeAlertNotFound, CodeBlockNotFound, CodeSuggestionNotFound,
	}
	enum := doc.Components.Schemas["Error"].Properties["code"].Enum
	slices.Sort(codes)
	slices.Sort(enum)
	if !slices.Equal(codes, enum) {
		t.Errorf("Error.code enum %v differs from package codes %v", enum, codes)
	}
	events := []string{}
	for _, e := range []domain.EventType{
		domain.EventOffRoute, domain.EventMissedStop, domain.EventStopEarly, domain.EventStopLate,
		domain.EventCheckpointMissed, domain.EventCheckpointEarly, domain.EventCheckpointLate,
		domain.EventObservationGap, domain.EventLinkOutage, domain.EventPositionSpike, domain.EventSpeedInvalid,
		domain.EventSpeedSuspect, domain.EventGrossPosition, domain.EventCoordInvalid, domain.EventLongDwell,
		domain.EventGNSSInterference, domain.EventLowAccuracy, domain.EventOdometerDetour, domain.EventRouteIncomplete,
		domain.EventSectionSkipped, domain.EventPreDeparture, domain.EventFrozenPosition, domain.EventBufferReplay,
		domain.EventTeleportRun, domain.EventAxisSwapped, domain.EventWarmup, domain.EventClockSkew, domain.EventSpeedUnitsSuspect,
	} {
		events = append(events, string(e))
	}
	documentedEvents := doc.Components.Schemas["Event"].Properties["type"].Enum
	slices.Sort(events)
	slices.Sort(documentedEvents)
	if !slices.Equal(events, documentedEvents) {
		t.Errorf("Event.type enum %v differs from domain event types %v", documentedEvents, events)
	}
	outcomes := doc.Components.Schemas["ReviewItem"].Properties["outcome"].Enum
	if !slices.Equal(outcomes, []string{ports.ReviewUnassigned, ports.ReviewAmbiguous}) {
		t.Errorf("ReviewItem.outcome enum %v", outcomes)
	}
}
