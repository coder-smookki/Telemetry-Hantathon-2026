// Package mapmatch - клиент сервиса привязки треков к дорожному графу OSRM
// (/match) и правило, отделяющее дрейф GPS от реального движения по дорогам.
// Пакет не требуется для вердикта: при недоступности OSRM вызывающий код
// получает ErrUnavailable и продолжает работу без признаков привязки.
package mapmatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"transitlab/internal/domain"
)

// Ошибки клиента; проверяются через errors.Is.
var (
	// ErrUnavailable - OSRM недоступен или ответил не по протоколу (сеть,
	// тайм-аут, 5xx, 408, 429, неразборчивый или слишком большой ответ).
	// Вызывающий код переходит на работу без привязки.
	ErrUnavailable = errors.New("mapmatch: osrm unavailable")
	// ErrNoMatch - OSRM не нашёл дорог для трека (коды NoMatch и NoSegment).
	// Это признак для правила, а не отказ сервиса.
	ErrNoMatch = errors.New("mapmatch: no matching")
	// ErrRejected - OSRM отклонил запрос как некорректный (InvalidQuery,
	// InvalidValue, InvalidOptions, TooBig и другие коды ответов 4xx).
	ErrRejected = errors.New("mapmatch: request rejected")
	// ErrInvalidInput - точки не прошли локальную проверку до отправки запроса.
	ErrInvalidInput = errors.New("mapmatch: invalid input")
)

// Значения конфигурации по умолчанию. DefaultMaxPoints не должен превышать
// параметр --max-matching-size сервера osrm-routed; DefaultRadiusM - стандартное
// отклонение GPS в метрах, на котором откалибровано правило DefaultRule.
const (
	DefaultProfile   = "driving"
	DefaultTimeout   = 2 * time.Second
	DefaultMaxPoints = 100
	DefaultRadiusM   = 25.0
)

// maxResponseBytes - предельный размер тела ответа OSRM в байтах; больший ответ
// считается нарушением протокола (ErrUnavailable).
const maxResponseBytes = 8 << 20

// Config - параметры клиента. BaseURL - адрес osrm-routed со схемой http или
// https без завершающей косой черты (например http://127.0.0.1:5000); Profile -
// имя профиля в пути запроса (пусто - DefaultProfile); Timeout - предельное время
// одного запроса (0 - DefaultTimeout); MaxPoints - предельное число точек одного
// запроса (0 - DefaultMaxPoints); DefaultRadiusM - стандартное отклонение GPS в
// метрах для точек без своей оценки (0 - DefaultRadiusM); HTTPClient - транспорт
// (nil - новый http.Client без собственного тайм-аута).
type Config struct {
	BaseURL        string
	Profile        string
	Timeout        time.Duration
	MaxPoints      int
	DefaultRadiusM float64
	HTTPClient     *http.Client
}

// Point - точка трека для привязки: Pos - координаты WGS84 в градусах, Time -
// время события (в запрос уходят целые секунды Unix), RadiusM - стандартное
// отклонение GPS в метрах (0 - значение клиента по умолчанию).
type Point struct {
	Pos     domain.LatLon
	Time    time.Time
	RadiusM float64
}

// Tracepoint - результат привязки одной входной точки. Matched=false означает,
// что OSRM исключил точку как выброс (null в ответе), остальные поля тогда
// нулевые. Pos - привязанные координаты; DistanceM - расстояние от входной точки
// до привязанной в метрах; MatchingIndex - индекс в Result.Matchings;
// WaypointIndex - индекс внутри сопоставления; Alternatives - число вероятных
// альтернатив; Name - название улицы из OSM.
type Tracepoint struct {
	Matched       bool
	Pos           domain.LatLon
	DistanceM     float64
	MatchingIndex int
	WaypointIndex int
	Alternatives  int
	Name          string
}

// Matching - непрерывный участок привязки: Confidence - уверенность OSRM от 0 до
// 1; DistanceM и DurationS - длина в метрах и время в секундах по графу;
// Geometry - привязанная линия в градусах.
type Matching struct {
	Confidence float64
	DistanceM  float64
	DurationS  float64
	Geometry   []domain.LatLon
}

// Result - разобранный ответ /match с кодом Ok: Tracepoints - по одной на каждую
// входную точку в исходном порядке, Matchings - сопоставления.
type Result struct {
	Tracepoints []Tracepoint
	Matchings   []Matching
}

// Error - ответ OSRM с ошибкой: Status - HTTP-статус, Code и Message - код и
// сообщение сервера (могут быть пустыми). Unwrap возвращает ErrNoMatch,
// ErrRejected или ErrUnavailable.
type Error struct {
	Status  int
	Code    string
	Message string
	kind    error
}

// Error возвращает текст ошибки с видом, статусом, кодом и сообщением OSRM.
func (e *Error) Error() string {
	return fmt.Sprintf("%v: status %d, code %q: %s", e.kind, e.Status, e.Code, e.Message)
}

// Unwrap возвращает вид ошибки для errors.Is.
func (e *Error) Unwrap() error { return e.kind }

// Client - клиент OSRM /match; безопасен для параллельного использования.
type Client struct {
	base    string
	profile string
	timeout time.Duration
	maxPts  int
	radius  float64
	http    *http.Client
}

// New проверяет конфигурацию и создаёт клиент. Ошибка ErrInvalidInput - при
// пустом или некорректном BaseURL, недопустимом профиле, отрицательных пределах
// или радиусе.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" {
		return nil, fmt.Errorf("%w: base url %q", ErrInvalidInput, cfg.BaseURL)
	}
	c := &Client{
		base:    strings.TrimRight(cfg.BaseURL, "/"),
		profile: cfg.Profile,
		timeout: cfg.Timeout,
		maxPts:  cfg.MaxPoints,
		radius:  cfg.DefaultRadiusM,
		http:    cfg.HTTPClient,
	}
	if c.profile == "" {
		c.profile = DefaultProfile
	}
	if strings.ContainsAny(c.profile, "/?#;, ") {
		return nil, fmt.Errorf("%w: profile %q", ErrInvalidInput, c.profile)
	}
	if c.timeout < 0 || c.maxPts < 0 || c.radius < 0 || math.IsNaN(c.radius) || math.IsInf(c.radius, 0) {
		return nil, fmt.Errorf("%w: negative or non-finite limits", ErrInvalidInput)
	}
	if c.timeout == 0 {
		c.timeout = DefaultTimeout
	}
	if c.maxPts == 0 {
		c.maxPts = DefaultMaxPoints
	}
	if c.maxPts < 2 {
		return nil, fmt.Errorf("%w: max points %d < 2", ErrInvalidInput, c.maxPts)
	}
	if c.radius == 0 {
		c.radius = DefaultRadiusM
	}
	if c.http == nil {
		c.http = &http.Client{}
	}
	return c, nil
}

// MaxPoints возвращает предельное число точек одного запроса.
func (c *Client) MaxPoints() int { return c.maxPts }

// Match выполняет один запрос /match для pts: от 2 до MaxPoints точек с
// конечными координатами и строго возрастающим временем в целых секундах.
// Запрос несёт радиусы, метки времени, gaps=split, tidy=false и полную
// геометрию GeoJSON. Ожидание ограничено меньшим из Timeout и срока ctx.
// Ошибки: ErrInvalidInput - локальная проверка; ErrUnavailable - сеть,
// тайм-аут, отмена ctx, 5xx, нарушение протокола; ErrNoMatch - дорог не
// найдено; ErrRejected - запрос отклонён. Три последних вида при ответе сервера
// приходят как *Error.
func (c *Client) Match(ctx context.Context, pts []Point) (Result, error) {
	target, err := c.matchURL(pts)
	if err != nil {
		return Result{}, err
	}
	status, body, err := c.get(ctx, target)
	if err != nil {
		return Result{}, err
	}
	return decodeMatch(status, body, len(pts))
}

// Nearest возвращает расстояние в метрах от точки p до ближайшего ребра графа
// (/nearest, number=1) независимо от трека. Ошибки: ErrInvalidInput -
// координаты вне диапазона; ErrUnavailable, ErrNoMatch, ErrRejected - как у Match.
func (c *Client) Nearest(ctx context.Context, p domain.LatLon) (float64, error) {
	if !validLatLon(p) {
		return 0, fmt.Errorf("%w: coordinates out of range", ErrInvalidInput)
	}
	target := c.base + "/nearest/v1/" + c.profile + "/" +
		strconv.FormatFloat(p.Lon, 'f', 7, 64) + "," + strconv.FormatFloat(p.Lat, 'f', 7, 64) + "?number=1"
	status, body, err := c.get(ctx, target)
	if err != nil {
		return 0, err
	}
	var w struct {
		Code      string `json:"code"`
		Message   string `json:"message"`
		Waypoints []struct {
			Distance float64 `json:"distance"`
		} `json:"waypoints"`
	}
	decodeErr := json.NewDecoder(bytes.NewReader(body)).Decode(&w)
	if err := statusError(status, w.Code, w.Message, decodeErr); err != nil {
		return 0, err
	}
	if len(w.Waypoints) == 0 {
		return 0, &Error{Status: status, Code: w.Code, Message: "no waypoints", kind: ErrUnavailable}
	}
	return w.Waypoints[0].Distance, nil
}

// get выполняет GET target с ограничением времени Timeout и возвращает статус и
// тело ответа не больше maxResponseBytes. Ошибка ErrUnavailable - сеть,
// тайм-аут, отмена ctx или слишком большой ответ.
func (c *Client) get(ctx context.Context, target string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: read body: %w", ErrUnavailable, err)
	}
	if len(body) > maxResponseBytes {
		return 0, nil, &Error{Status: resp.StatusCode, Message: "response too large", kind: ErrUnavailable}
	}
	return resp.StatusCode, body, nil
}

// statusError переводит статус, код и сообщение OSRM и ошибку разбора JSON в
// *Error нужного вида; nil означает ответ 200 с кодом Ok.
func statusError(status int, code, message string, decodeErr error) error {
	switch {
	case status >= 500 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests:
		return &Error{Status: status, Code: code, Message: message, kind: ErrUnavailable}
	case decodeErr != nil && status == http.StatusOK:
		return &Error{Status: status, Message: "malformed json: " + decodeErr.Error(), kind: ErrUnavailable}
	case decodeErr != nil:
		return &Error{Status: status, Message: "malformed json: " + decodeErr.Error(), kind: ErrRejected}
	case code == "NoMatch" || code == "NoSegment":
		return &Error{Status: status, Code: code, Message: message, kind: ErrNoMatch}
	case status != http.StatusOK || code != "Ok":
		return &Error{Status: status, Code: code, Message: message, kind: ErrRejected}
	}
	return nil
}

// matchURL проверяет точки и собирает адрес запроса /match. Ошибка
// ErrInvalidInput - при неверном числе точек, координатах, радиусе или порядке
// времени.
func (c *Client) matchURL(pts []Point) (string, error) {
	if len(pts) < 2 || len(pts) > c.maxPts {
		return "", fmt.Errorf("%w: %d points, want 2..%d", ErrInvalidInput, len(pts), c.maxPts)
	}
	coords := make([]string, len(pts))
	radiuses := make([]string, len(pts))
	stamps := make([]string, len(pts))
	for i, p := range pts {
		if !validLatLon(p.Pos) {
			return "", fmt.Errorf("%w: point %d coordinates out of range", ErrInvalidInput, i)
		}
		r := p.RadiusM
		if r == 0 {
			r = c.radius
		}
		if r < 0 || math.IsNaN(r) || math.IsInf(r, 0) {
			return "", fmt.Errorf("%w: point %d radius %v", ErrInvalidInput, i, p.RadiusM)
		}
		if i > 0 && p.Time.Unix() <= pts[i-1].Time.Unix() {
			return "", fmt.Errorf("%w: point %d time is not strictly increasing in seconds", ErrInvalidInput, i)
		}
		coords[i] = strconv.FormatFloat(p.Pos.Lon, 'f', 7, 64) + "," + strconv.FormatFloat(p.Pos.Lat, 'f', 7, 64)
		radiuses[i] = strconv.FormatFloat(r, 'f', -1, 64)
		stamps[i] = strconv.FormatInt(p.Time.Unix(), 10)
	}
	return c.base + "/match/v1/" + c.profile + "/" + strings.Join(coords, ";") +
		"?radiuses=" + strings.Join(radiuses, ";") +
		"&timestamps=" + strings.Join(stamps, ";") +
		"&gaps=split&tidy=false&overview=full&geometries=geojson", nil
}

// validLatLon сообщает, что координаты конечны и лежат в допустимых диапазонах WGS84.
func validLatLon(p domain.LatLon) bool {
	return !math.IsNaN(p.Lat) && !math.IsNaN(p.Lon) && p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180
}

// wireMatch - JSON-ответ OSRM /match в той части, которую использует клиент.
type wireMatch struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Matchings []struct {
		Confidence float64 `json:"confidence"`
		Distance   float64 `json:"distance"`
		Duration   float64 `json:"duration"`
		Geometry   struct {
			Coordinates [][]float64 `json:"coordinates"`
		} `json:"geometry"`
	} `json:"matchings"`
	Tracepoints []*struct {
		Location          []float64 `json:"location"`
		Distance          float64   `json:"distance"`
		Name              string    `json:"name"`
		MatchingsIndex    int       `json:"matchings_index"`
		WaypointIndex     int       `json:"waypoint_index"`
		AlternativesCount int       `json:"alternatives_count"`
	} `json:"tracepoints"`
}

// decodeMatch разбирает ответ со статусом status и телом body для n входных
// точек. Возвращает Result для кода Ok или *Error с видом ошибки по статусу и
// коду OSRM; несоответствие числа точек или индексов - ErrUnavailable.
func decodeMatch(status int, body []byte, n int) (Result, error) {
	var w wireMatch
	decodeErr := json.NewDecoder(bytes.NewReader(body)).Decode(&w)
	if err := statusError(status, w.Code, w.Message, decodeErr); err != nil {
		return Result{}, err
	}
	if len(w.Tracepoints) != n {
		return Result{}, &Error{Status: status, Code: w.Code, Message: fmt.Sprintf("%d tracepoints for %d points", len(w.Tracepoints), n), kind: ErrUnavailable}
	}
	res := Result{Tracepoints: make([]Tracepoint, n), Matchings: make([]Matching, len(w.Matchings))}
	for i, m := range w.Matchings {
		geom := make([]domain.LatLon, 0, len(m.Geometry.Coordinates))
		for _, c := range m.Geometry.Coordinates {
			if len(c) >= 2 {
				geom = append(geom, domain.LatLon{Lon: c[0], Lat: c[1]})
			}
		}
		res.Matchings[i] = Matching{Confidence: m.Confidence, DistanceM: m.Distance, DurationS: m.Duration, Geometry: geom}
	}
	for i, tp := range w.Tracepoints {
		if tp == nil {
			continue
		}
		if len(tp.Location) < 2 || tp.MatchingsIndex < 0 || tp.MatchingsIndex >= len(res.Matchings) {
			return Result{}, &Error{Status: status, Code: w.Code, Message: fmt.Sprintf("tracepoint %d is inconsistent", i), kind: ErrUnavailable}
		}
		res.Tracepoints[i] = Tracepoint{
			Matched:       true,
			Pos:           domain.LatLon{Lon: tp.Location[0], Lat: tp.Location[1]},
			DistanceM:     tp.Distance,
			MatchingIndex: tp.MatchingsIndex,
			WaypointIndex: tp.WaypointIndex,
			Alternatives:  tp.AlternativesCount,
			Name:          tp.Name,
		}
	}
	return res, nil
}
