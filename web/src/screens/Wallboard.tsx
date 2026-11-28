/**
 * Обзор во весь экран для большого монитора диспетчерской (табло - часть
 * диспетчерской, а не отдельная роль): только чтение, крупный шрифт,
 * тёмная схема высокой контрастности, часы, свежесть данных, главные
 * счётчики и рейсы, требующие внимания. Обновляется потоком изменений;
 * навигации нет, кроме выхода из полноэкранного режима.
 */
import { useMemo } from 'react';
import { useLive } from '../app/context';
import { formatRoute } from '../app/router';
import { Icon } from '../components/Icon';
import { Logo } from '../components/Logo';
import { formatClock, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { attentionRank, needsAttention, reasonText, resultView, statusView } from '../domain/verdict';
import { freshnessView } from '../live/freshness';
import { sortedFleet, sortedTrips } from '../live/store';
import { overviewCounts } from './Overview';

/** Выходит из полноэкранного режима браузера, если он включён. */
function exitFullscreen(): void {
  if (document.fullscreenElement && typeof document.exitFullscreen === 'function') {
    document.exitFullscreen().catch(() => undefined);
  }
}

/** Сколько рейсов внимания помещается на табло. */
const BOARD_ROWS = 8;

/** Экран табло. */
export function Wallboard() {
  const { state, online, now } = useLive();
  const trips = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const fleet = useMemo(() => sortedFleet(state.fleet), [state.fleet]);
  const counts = overviewCounts(trips, fleet, now + state.serverOffsetMs);
  const attention = trips.filter(needsAttention).sort((a, b) => attentionRank(a) - attentionRank(b) || b.planned_start.localeCompare(a.planned_start));
  const fresh = freshnessView(state, online, now);
  const nowIso = new Date(now).toISOString();
  return (
    <main className="board" id="main" aria-label="Обзор во весь экран">
      <header className="board__head">
        <Logo inverse />
        <p className="board__clock" aria-label={`Время ${formatTime(nowIso)}`}>
          {formatClock(nowIso)}
          <span className="board__tz">{timeZoneLabel(new Date(now))}</span>
        </p>
        <p className={`board__fresh board__fresh--${fresh.kind}`} role="status">
          <Icon name={fresh.kind === 'live' ? 'signal' : fresh.kind === 'offline' ? 'offline' : 'alert'} size={28} />
          {fresh.label}
        </p>
      </header>
      {fresh.kind !== 'live' ? <p className="board__warning">{fresh.detail}. Значения ниже могут быть неактуальны.</p> : null}
      <section className="board__metrics" aria-label="Сводка">
        <div className="board__metric">
          <p className="board__value">{counts.inProgress}</p>
          <p className="board__label">в пути</p>
        </div>
        <div className="board__metric board__metric--fail">
          <p className="board__value">{counts.failing}</p>
          <p className="board__label">с незачётом</p>
        </div>
        <div className={`board__metric ${counts.decisions > 0 ? 'board__metric--unknown' : ''}`}>
          <p className="board__value">{counts.decisions}</p>
          <p className="board__label">ждут решения</p>
        </div>
        <div className="board__metric">
          <p className="board__value">
            {counts.passed}/{counts.finished}
          </p>
          <p className="board__label">зачтено из завершённых</p>
        </div>
        <div className={`board__metric ${counts.staleVehicles > 0 ? 'board__metric--unknown' : ''}`}>
          <p className="board__value">{counts.staleVehicles}</p>
          <p className="board__label">ТС без свежих данных</p>
        </div>
      </section>
      <section className="board__list" aria-labelledby="board-attention">
        <h2 id="board-attention">Требуют внимания</h2>
        {attention.length === 0 ? (
          <p className="board__empty">
            <Icon name="check" size={32} /> Нет рейсов с незачётом или нехваткой данных
          </p>
        ) : (
          <ol>
            {attention.slice(0, BOARD_ROWS).map((t) => {
              const r = resultView(t.result, t.lifecycle);
              return (
                <li key={t.trip_id} className={`board__row board__row--${r.tone}`}>
                  <span className="board__trip">{t.trip_id}</span>
                  <span className="board__vehicle">{t.vehicle_id || 'ТС не назначено'}</span>
                  <span className="board__window">{formatWindow(t.planned_start, t.planned_end)}</span>
                  <span className="board__result">
                    <Icon name={r.glyph} size={28} />
                    {r.label}, {statusView(t.status).label.toLowerCase()}
                  </span>
                  <span className="board__reasons">{t.reason_codes.map(reasonText).join('; ') || 'причина уточняется'}</span>
                </li>
              );
            })}
          </ol>
        )}
        {attention.length > BOARD_ROWS ? <p className="board__more">И ещё {attention.length - BOARD_ROWS}</p> : null}
      </section>
      <a className="board__exit" href={formatRoute({ name: 'overview' })} onClick={exitFullscreen}>
        Выйти из полноэкранного режима
      </a>
    </main>
  );
}
