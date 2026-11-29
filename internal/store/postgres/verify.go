package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"transitlab/internal/domain"
)

const selectChainsSQL = `
SELECT tenant_id, trip_id, revision, status, COALESCE(content_sha256, ''), COALESCE(prev_sha256, ''), committed_at, payload
FROM verdict_revisions
WHERE ($1::text = '' OR tenant_id = $1::text) AND ($2::text = '' OR trip_id = $2::text)
ORDER BY tenant_id, trip_id, revision`

// ChainBreak - нарушение цепочки ревизий: рейс арендатора, номер ревизии
// и описание (на английском, для журнала инженера).
type ChainBreak struct {
	TenantID string `json:"tenant_id"`
	TripID   string `json:"trip_id"`
	Revision int    `json:"revision"`
	Reason   string `json:"reason"`
}

// ChainReport - итог VerifyChains: число проверенных цепочек (рейсов) и
// ревизий, ревизий с проверенным хешем содержания (Verified), ревизий до
// волны 5 без хеша (Legacy) и найденные нарушения.
type ChainReport struct {
	Trips     int          `json:"trips"`
	Revisions int          `json:"revisions"`
	Verified  int          `json:"verified"`
	Legacy    int          `json:"legacy"`
	Breaks    []ChainBreak `json:"breaks"`
}

// chainCursor - состояние проверки текущей цепочки: ключ рейса, номер,
// статус и хеш предыдущей ревизии, был ли в цепочке хеш.
type chainCursor struct {
	tenant, trip string
	revision     int
	status       domain.VerdictStatus
	content      string
	hashed       bool
}

// VerifyChains проверяет хеш-цепочки ревизий (бэклог 22, product-19)
// арендатора tenantID и рейса tripID (пусто - все), читая ревизии потоком:
// номера идут с 1 без пропусков; payload ревизии называет тот же рейс,
// арендатора и номер; у ревизии с хешем content_sha256 столбца равен
// ContentSHA256 payload и domain.RevisionDigest(payload), а prev_sha256
// (столбец и payload) равен content_sha256 предыдущей ревизии (пусто для
// первой и после ревизии без хеша); после ревизии с хешем нет ревизии без
// хеша; нет предварительной ревизии после окончательной; committed_at
// payload совпадает со столбцом. Изменённый байт payload или подменённая
// ревизия дают нарушение с номером ревизии. Ошибка - сбой чтения базы.
func (s *Store) VerifyChains(ctx context.Context, tenantID, tripID string) (ChainReport, error) {
	rows, err := s.pool.Query(ctx, selectChainsSQL, tenantID, tripID)
	if err != nil {
		return ChainReport{}, fmt.Errorf("postgres: verify chains: %w", err)
	}
	defer rows.Close()
	rep := ChainReport{Breaks: []ChainBreak{}}
	var cur chainCursor
	for rows.Next() {
		var (
			tenant, trip, status, content, prev string
			revision                            int
			committed                           time.Time
			payload                             []byte
		)
		if err := rows.Scan(&tenant, &trip, &revision, &status, &content, &prev, &committed, &payload); err != nil {
			return rep, fmt.Errorf("postgres: verify chains: %w", err)
		}
		if tenant != cur.tenant || trip != cur.trip {
			cur = chainCursor{tenant: tenant, trip: trip}
			rep.Trips++
		}
		rep.Revisions++
		fail := func(format string, args ...any) {
			rep.Breaks = append(rep.Breaks, ChainBreak{TenantID: tenant, TripID: trip, Revision: revision, Reason: fmt.Sprintf(format, args...)})
		}
		if revision != cur.revision+1 {
			fail("revision %d follows revision %d", revision, cur.revision)
		}
		if cur.status == domain.StatusFinal && domain.VerdictStatus(status) == domain.StatusProvisional {
			fail("provisional revision after a final one")
		}
		var v domain.Verdict
		if err := json.Unmarshal(payload, &v); err != nil {
			fail("payload does not decode: %v", err)
		} else {
			checkRevisionPayload(v, tenant, trip, revision, status, content, prev, committed, cur, fail)
		}
		switch {
		case content == "" && cur.hashed:
			fail("revision without content hash after a hashed revision")
		case content == "":
			rep.Legacy++
		default:
			rep.Verified++
			cur.hashed = true
		}
		cur.revision, cur.status, cur.content = revision, domain.VerdictStatus(status), content
	}
	if err := rows.Err(); err != nil {
		return rep, fmt.Errorf("postgres: verify chains: %w", err)
	}
	return rep, nil
}

// checkRevisionPayload сверяет декодированную ревизию v со столбцами
// строки и предыдущей ревизией cur и сообщает расхождения через fail.
func checkRevisionPayload(v domain.Verdict, tenant, trip string, revision int, status, content, prev string, committed time.Time, cur chainCursor, fail func(string, ...any)) {
	if v.TenantID != tenant || v.TripID != trip || v.Revision != revision || string(v.Status) != status {
		fail("payload names %s/%s revision %d %s", v.TenantID, v.TripID, v.Revision, v.Status)
	}
	if content == "" {
		if v.ContentSHA256 != "" {
			fail("payload has a content hash that the row does not")
		}
		return
	}
	digest, err := domain.RevisionDigest(v)
	switch {
	case err != nil:
		fail("content digest: %v", err)
	case v.ContentSHA256 != content:
		fail("payload content hash %s differs from the row %s", v.ContentSHA256, content)
	case digest != content:
		fail("content changed: digest %s, stored %s", digest, content)
	}
	if prev != cur.content || v.PrevSHA256 != cur.content {
		fail("previous hash %s (payload %s) does not match revision %d hash %s", prev, v.PrevSHA256, cur.revision, cur.content)
	}
	if !v.CommittedAt.Equal(committed) {
		fail("payload committed_at %s differs from the row %s", v.CommittedAt.Format(time.RFC3339Nano), committed.UTC().Format(time.RFC3339Nano))
	}
}
