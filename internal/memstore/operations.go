package memstore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// ErrDuplicateZone возвращается AddZone, если у арендатора уже есть зона с
// тем же идентификатором (в том числе снятая).
var ErrDuplicateZone = errors.New("memstore: duplicate zone id")

// Audit - журнал аудита в памяти: записи хранятся в порядке добавления и
// получают Seq с 1 без пропусков. Безопасен для конкурентного
// использования.
type Audit struct {
	mu      sync.RWMutex
	records []ports.AuditRecord
}

var _ ports.AuditLog = (*Audit)(nil)

// NewAudit создаёт пустой журнал аудита.
func NewAudit() *Audit { return &Audit{} }

// AppendAudit реализует ports.AuditLog: сохраняет копию rec
// (ports.AuditRecord.Clean) с очередным Seq. Пустые TenantID, Actor или
// Action - ErrEmptyKey.
func (a *Audit) AppendAudit(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return ports.AuditRecord{}, err
	}
	if rec.TenantID == "" || rec.Actor == "" || rec.Action == "" {
		return ports.AuditRecord{}, fmt.Errorf("%w: audit record needs tenant, actor and action", ErrEmptyKey)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec = cloneAudit(rec.Clean())
	rec.Seq = int64(len(a.records)) + 1
	a.records = append(a.records, rec)
	return cloneAudit(rec), nil
}

// Audit реализует ports.AuditLog: копии записей арендатора, удовлетворяющих
// q, по возрастанию Seq (при q.Newest - по убыванию).
func (a *Audit) Audit(ctx context.Context, tenantID string, q ports.AuditQuery) ([]ports.AuditRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := []ports.AuditRecord{}
	n := len(a.records)
	for i := 0; i < n; i++ {
		r := a.records[i]
		if q.Newest {
			r = a.records[n-1-i]
		}
		if r.TenantID != tenantID || !q.Match(r) {
			continue
		}
		out = append(out, cloneAudit(r))
		if q.Limit > 0 && len(out) >= q.Limit {
			break
		}
	}
	return out, nil
}

// Zones - зоны помех в памяти по арендаторам. Снятая зона хранится с
// отметкой и не возвращается Zones. Безопасно для конкурентного
// использования.
type Zones struct {
	mu      sync.RWMutex
	byID    map[zoneKey]domain.InterferenceZone
	removed map[zoneKey]bool
}

// zoneKey - ключ зоны: арендатор и идентификатор.
type zoneKey struct {
	tenant, id string
}

var _ ports.ZoneStore = (*Zones)(nil)

// NewZones создаёт пустое хранилище зон помех.
func NewZones() *Zones {
	return &Zones{byID: map[zoneKey]domain.InterferenceZone{}, removed: map[zoneKey]bool{}}
}

// AddZone реализует ports.ZoneStore. Пустые TenantID или ID - ErrEmptyKey,
// повтор идентификатора - ErrDuplicateZone.
func (s *Zones) AddZone(ctx context.Context, z domain.InterferenceZone) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if z.TenantID == "" || z.ID == "" {
		return ErrEmptyKey
	}
	k := zoneKey{z.TenantID, z.ID}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.byID[k]; dup {
		return ErrDuplicateZone
	}
	s.byID[k] = z
	return nil
}

// RemoveZone реализует ports.ZoneStore: отмечает действующую зону снятой.
// Автор и время снятия хранилищем памяти не сохраняются (их фиксирует
// журнал аудита).
func (s *Zones) RemoveZone(ctx context.Context, tenantID, zoneID, _ string, _ time.Time) (domain.InterferenceZone, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.InterferenceZone{}, false, err
	}
	k := zoneKey{tenantID, zoneID}
	s.mu.Lock()
	defer s.mu.Unlock()
	z, ok := s.byID[k]
	if !ok || s.removed[k] {
		return domain.InterferenceZone{}, false, nil
	}
	s.removed[k] = true
	return z, true, nil
}

// Zones реализует ports.ZoneStore: действующие зоны арендатора по
// возрастанию (CreatedAt, ID).
func (s *Zones) Zones(ctx context.Context, tenantID string) ([]domain.InterferenceZone, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.InterferenceZone{}
	for k, z := range s.byID {
		if k.tenant == tenantID && !s.removed[k] {
			out = append(out, z)
		}
	}
	SortZones(out)
	return out, nil
}

// SortZones упорядочивает зоны по времени создания, затем по
// идентификатору.
func SortZones(zs []domain.InterferenceZone) {
	sort.Slice(zs, func(i, j int) bool {
		if !zs[i].CreatedAt.Equal(zs[j].CreatedAt) {
			return zs[i].CreatedAt.Before(zs[j].CreatedAt)
		}
		return zs[i].ID < zs[j].ID
	})
}

// Beacons - посещения остановок по Bluetooth-маякам в памяти,
// упорядоченные по устройству. Новое посещение получает IngestOffset - номер
// сохранения, растущий в порядке записи (next). Безопасно для конкурентного
// использования.
type Beacons struct {
	mu       sync.RWMutex
	byDevice map[deviceKey][]domain.StopBeaconVisit
	seen     map[beaconKey]bool
	next     int64
}

// beaconKey - ключ посещения маяка.
type beaconKey struct {
	tenant, source, device, beacon string
	at                             int64
}

var _ ports.BeaconStore = (*Beacons)(nil)

// NewBeacons создаёт пустую историю посещений маяков.
func NewBeacons() *Beacons {
	return &Beacons{byDevice: map[deviceKey][]domain.StopBeaconVisit{}, seen: map[beaconKey]bool{}}
}

// AddVisit реализует ports.BeaconStore: новое посещение сохраняется со
// следующим номером сохранения IngestOffset (номер из v не используется).
// Пустые арендатор, источник, устройство, маяк или нулевое время -
// ErrEmptyKey.
func (s *Beacons) AddVisit(ctx context.Context, v domain.StopBeaconVisit) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if v.TenantID == "" || v.SourceID == "" || v.DeviceID == "" || v.BeaconID == "" || v.EventTime.IsZero() {
		return false, ErrEmptyKey
	}
	k := beaconKey{v.TenantID, v.SourceID, v.DeviceID, v.BeaconID, v.EventTime.UnixNano()}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen[k] {
		return false, nil
	}
	s.seen[k] = true
	s.next++
	v.IngestOffset = s.next
	dk := deviceKey{v.TenantID, v.DeviceID}
	list := s.byDevice[dk]
	at := sort.Search(len(list), func(i int) bool { return beaconBefore(v, list[i]) })
	s.byDevice[dk] = slices.Insert(list, at, v)
	return true, nil
}

// Visits реализует ports.BeaconStore: начало интервала находится двоичным
// поиском по упорядоченному списку устройства.
func (s *Beacons) Visits(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.StopBeaconVisit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.StopBeaconVisit{}
	list := s.byDevice[deviceKey{tenantID, deviceID}]
	for i := sort.Search(len(list), func(i int) bool { return !list[i].EventTime.Before(from) }); i < len(list) && !list[i].EventTime.After(to); i++ {
		out = append(out, list[i])
	}
	return out, nil
}

// beaconBefore сообщает, идёт ли посещение a раньше b в порядке
// SortBeaconVisits (время, маяк, источник).
func beaconBefore(a, b domain.StopBeaconVisit) bool {
	if !a.EventTime.Equal(b.EventTime) {
		return a.EventTime.Before(b.EventTime)
	}
	if a.BeaconID != b.BeaconID {
		return a.BeaconID < b.BeaconID
	}
	return a.SourceID < b.SourceID
}

// SortBeaconVisits упорядочивает посещения маяков по времени, маяку и
// источнику.
func SortBeaconVisits(vs []domain.StopBeaconVisit) {
	sort.SliceStable(vs, func(i, j int) bool { return beaconBefore(vs[i], vs[j]) })
}

// cloneAudit возвращает глубокую копию записи журнала аудита.
func cloneAudit(r ports.AuditRecord) ports.AuditRecord {
	r.From = clonePtr(r.From)
	r.To = clonePtr(r.To)
	r.Revised = cloneStrings(r.Revised)
	return r
}
