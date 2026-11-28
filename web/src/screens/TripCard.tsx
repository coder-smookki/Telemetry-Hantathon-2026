/**
 * Карточка рейса: быстрые действия по роли (ручной зачёт и незачёт с
 * причиной, отмена, пересчёт, проверка доказательств, связь с водителем),
 * решение с критериями A, B, C и статусом (предварительный или
 * окончательный), карта доказательств, таблица остановок с маяками и
 * одометром, нарушения, разрывы данных, события качества ГЛОНАСС/GPS,
 * длительные стоянки, полнота и история ревизий. Когда поток сообщает о
 * новой ревизии рейса или действие изменило решение, карточка и история
 * перечитываются без мигания экрана.
 */
import { useCallback } from 'react';
import type { TripCard } from '../api/types';
import { useLive, useSession } from '../app/context';
import { formatRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { EvidenceMap } from '../components/EvidenceMap';
import { Icon } from '../components/Icon';
import { TripActionsBar } from '../components/TripActions';
import { CoverageFacts, EventsTable, RevisionHistory, StopsTable, VerdictPanel } from '../components/TripParts';
import { Card, Chip, ErrorState, Loading, PageHeader } from '../components/ui';
import { formatWindow, timeZoneLabel } from '../domain/format';
import { lifecycleView, statusView, verdictResultView } from '../domain/verdict';

/** Экран карточки рейса tripId. */
export function TripCardScreen({ tripId }: { tripId: string }) {
  const { client, signOut } = useSession();
  const { state, now } = useLive();
  const liveRevision = state.trips[tripId]?.revision ?? 0;
  const card = useAsync(`trip:${tripId}`, (signal) => client.trip(tripId, signal), String(liveRevision));
  const revisions = useAsync(`revisions:${tripId}`, (signal) => client.revisions(tripId, signal), String(liveRevision));
  const summary = state.trips[tripId];
  const reloadCard = card.reload;
  const reloadRevisions = revisions.reload;
  const changed = useCallback(() => {
    reloadCard();
    reloadRevisions();
  }, [reloadCard, reloadRevisions]);
  const back = (
    <a className="back-link" href={formatRoute({ name: 'trips', query: { lifecycle: '', result: '', status: '', q: '' } })}>
      <Icon name="back" size={18} />
      Все рейсы
    </a>
  );

  if (card.loading) {
    return (
      <>
        {back}
        <PageHeader title={`Рейс ${tripId}`} />
        <Loading text="Загружаем карточку рейса" />
      </>
    );
  }
  if (!card.data) {
    return (
      <>
        {back}
        <PageHeader title={`Рейс ${tripId}`} />
        {card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null}
      </>
    );
  }
  const c: TripCard = card.data;
  const v = c.verdict;
  const vehicle = v.vehicle_id ?? summary?.vehicle_id ?? '';
  const plannedWindow = summary ? formatWindow(summary.planned_start, summary.planned_end) : '';
  const violations = (v.violations ?? []).filter((e) => e.type !== 'OFF_ROUTE');
  const deviations = (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE');
  const detourSeqs = (v.violations ?? []).filter((e) => (e.type as string) === 'ODOMETER_DETOUR' && e.stop_seq !== undefined).map((e) => e.stop_seq ?? 0);
  const stale = card.refreshing || liveRevision > c.revision;

  return (
    <>
      {back}
      <PageHeader
        title={`Рейс ${c.trip_id}`}
        subtitle={[vehicle ? `ТС ${vehicle}` : 'ТС не указано', `вариант ${c.pattern_id}`, plannedWindow ? `план ${plannedWindow} (${timeZoneLabel(new Date(now))})` : ''].filter((x) => x !== '').join(', ')}
        aside={
          <div className="cell-chips" aria-label="Состояние рейса">
            <Chip view={lifecycleView(c.lifecycle)} />
            <Chip view={statusView(c.status)} />
            <Chip view={verdictResultView(v)} />
          </div>
        }
      />
      <TripActionsBar card={c} onChanged={changed} />
      <p className="sr-only" aria-live="polite">
        {stale ? 'Получена новая ревизия решения, обновляем карточку' : `Показана ревизия ${c.revision}`}
      </p>
      {stale ? (
        <p className="banner banner--info">
          <Icon name="refresh" size={18} />
          Получена новая ревизия решения, обновляем карточку...
        </p>
      ) : null}
      {card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null}
      <div className="trip-grid">
        <div className="trip-grid__side">
          <Card title="Решение по рейсу" titleId="verdict-title">
            <VerdictPanel card={c} />
          </Card>
          <Card title="История ревизий" titleId="revisions-title">
            {revisions.loading ? <Loading text="Загружаем ревизии" /> : null}
            {revisions.error && !revisions.data ? <ErrorState error={revisions.error} onRetry={revisions.reload} onSignOut={signOut} /> : null}
            {revisions.data ? <RevisionHistory items={revisions.data.items} current={c.revision} /> : null}
          </Card>
        </div>
        <div className="trip-grid__main">
          <Card title="Карта доказательств" titleId="evidence-title" id="evidence">
            <EvidenceMap tripId={c.trip_id} verdict={v} />
          </Card>
          <Card title="Сходы с маршрута" titleId="deviations-title">
            <EventsTable events={deviations} empty="Сходов с маршрута не обнаружено." caption="Сходы с маршрута" />
          </Card>
          {violations.length > 0 ? (
            <Card title="Нарушения по остановкам, КП и пробегу" titleId="violations-title">
              <EventsTable events={violations} empty="" caption="Нарушения по остановкам, контрольным пунктам и пробегу по одометру" />
            </Card>
          ) : null}
          <Card title="Остановки и контрольные пункты" titleId="stops-title">
            <StopsTable stops={v.stops ?? []} detourSeqs={detourSeqs} />
          </Card>
          <Card title="Разрывы данных и качество ГЛОНАСС/GPS" titleId="quality-title">
            <h3 className="subhead">Разрывы наблюдений</h3>
            <EventsTable
              events={v.gaps ?? []}
              empty={c.coverage.gap_count > 0 ? `Разрывов: ${c.coverage.gap_count}; подробности сервер пока не передаёт.` : 'Разрывов не зафиксировано.'}
              caption="Разрывы наблюдений"
            />
            <h3 className="subhead">События качества ГЛОНАСС/GPS</h3>
            <EventsTable
              events={v.quality_events ?? []}
              empty="Выбросов координат, помех, подмены и недостоверной скорости не зафиксировано."
              caption="События качества ГЛОНАСС/GPS"
            />
            <h3 className="subhead">Полнота данных</h3>
            <CoverageFacts card={c} />
          </Card>
          <Card title="Длительные стоянки" titleId="dwells-title">
            <EventsTable events={v.dwells ?? []} empty="Длительных стоянок вне конечных не зафиксировано." caption="Длительные стоянки" />
          </Card>
        </div>
      </div>
    </>
  );
}
