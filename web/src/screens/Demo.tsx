/**
 * Генератор демо-данных (только демо-режим, для любой роли): выбор города
 * генерации (Сургут первым; городу достаётся половина ТС, и он же
 * становится городом обзора, рейсов и событий), параметры моделирования
 * движения ТС (число ТС, маршруты города, расписание, интервалы передачи,
 * шум) и доли сценариев (опоздания, потери ГЛОНАСС/GPS, связь с досылкой,
 * выбросы, сходы, срезки, стоянки; каждый город за план получает все
 * виды), перезапуск генерации в реальном времени, счётчики и сверка
 * обнаруженных модулем контроля событий и решений с эталонной разметкой
 * генератора. Эталон в решение рейса не входит. Перезапуск
 * подтверждается всплывающим уведомлением.
 */
import { useState } from 'react';
import { useCityChoice } from '../app/city';
import { useLive, useSession } from '../app/context';
import { formatRoute, tripRoute } from '../app/router';
import { useToast } from '../components/Toasts';
import { SpeedNumber } from '../components/SpeedText';
import { Card, Empty, PageHeader } from '../components/ui';
import { formatDateTime, formatDuration } from '../domain/format';
import type { DemoConfig, DemoScenario } from '../demo/handle';
import { resultView } from '../domain/verdict';

/** Поля сценария с подписями. */
const SCENARIO: { key: keyof DemoScenario; label: string }[] = [
  { key: 'deviationPct', label: 'Сходы с маршрута' },
  { key: 'shortcutPct', label: 'Срезки' },
  { key: 'delayPct', label: 'Опоздания вне окна' },
  { key: 'gpsLossPct', label: 'Потери ГЛОНАСС/GPS' },
  { key: 'outagePct', label: 'Потери связи с досылкой' },
  { key: 'spikePct', label: 'Выбросы координат' },
  { key: 'dwellPct', label: 'Длительные стоянки' },
];

/** Доля в процентах с одним знаком. */
function pct(a: number, b: number): string {
  return b > 0 ? `${(Math.round((a / b) * 1000) / 10).toLocaleString('ru-RU')} %` : '-';
}

/** Экран генератора демо-данных. */
export function DemoScreen() {
  const { demo } = useSession();
  const { now } = useLive();
  const notify = useToast();
  const [cfg, setCfg] = useState<DemoConfig | null>(() => demo?.config() ?? null);
  const { setCity } = useCityChoice();
  if (!demo || !cfg) {
    return <Empty title="Генератор доступен только в демо-режиме" />;
  }
  const stats = demo.stats();
  const qa = demo.qa();
  const cities = demo.cities();
  const focus = cities.find((c) => c.code === cfg.focus) ?? cities[0];
  const num = (v: string, lo: number, hi: number) => Math.min(hi, Math.max(lo, Math.round(Number(v) || lo)));
  return (
    <>
      <PageHeader title="Генератор демо-данных" subtitle="Действующие маршруты: Ханты-Мансийск, Мегион и Приобье (данные заказчика), Москва и Санкт-Петербург (OpenStreetMap); движение ТС смоделировано: расписание и сценарии событий в реальном времени" />
      <div className="metrics" role="group" aria-label="Генерация">
        <Metric2 label="ТС на маршрутах" value={stats.vehicles} note={`маршрутов: ${String(stats.routes)}`} dark />
        <Metric2 label="Рейсы" value={stats.trips} note={`в пути ${String(stats.inProgress)} · завершено ${String(stats.finished)}`} />
        <Metric2 label="Точки телематики" value={stats.pointsDelivered} note={`передано из ${String(stats.pointsGenerated)}`} />
        <Metric2 label="Ревизии решений" value={stats.revisions} note={`запуск ${formatDateTime(new Date(stats.startedAt).toISOString())}, идёт ${formatDuration((now - stats.startedAt) / 1000)}`} />
      </div>
      <div className="demo-grid">
        <Card title="Параметры генерации" titleId="gen-title">
          <div className="form__row">
            <label className="field">
              <span className="field__label">Автобусов</span>
              <input className="input" type="number" min={4} max={300} value={cfg.vehicles} onChange={(e) => { setCfg({ ...cfg, vehicles: num(e.target.value, 4, 300) }); }} />
            </label>
            <label className="field">
              <span className="field__label">История, мин</span>
              <input className="input" type="number" min={30} max={240} value={cfg.historyMin} onChange={(e) => { setCfg({ ...cfg, historyMin: num(e.target.value, 30, 240) }); }} />
            </label>
          </div>
          <label className="field">
            <span className="field__label">Город генерации</span>
            <select
              className="input"
              value={cfg.focus}
              onChange={(e) => {
                setCfg({ ...cfg, focus: e.target.value });
                setCity(e.target.value);
              }}
            >
              {cities.map((c) => (
                <option key={c.code} value={c.code}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
          <fieldset className="presets">
            <legend className="field__label">Маршруты города: {focus?.name ?? ''}</legend>
            {focus ? (
              <div>
                <div className="presets__list">
                  {focus.routes.map((r) => (
                    <button key={r} type="button" className="toggle-chip" aria-pressed={cfg.routes.includes(r)} onClick={() => { setCfg({ ...cfg, routes: cfg.routes.includes(r) ? cfg.routes.filter((x) => x !== r) : [...cfg.routes, r] }); }}>
                      № {r}
                    </button>
                  ))}
                </div>
              </div>
            ) : null}
          </fieldset>
          <div className="form__row">
            <label className="field">
              <span className="field__label">Плановая скорость, км/ч</span>
              <input className="input" type="number" min={10} max={40} value={cfg.planSpeedKmh} onChange={(e) => { setCfg({ ...cfg, planSpeedKmh: num(e.target.value, 10, 40) }); }} />
            </label>
            <label className="field">
              <span className="field__label">Отстой на конечной, мин</span>
              <input className="input" type="number" min={2} max={20} value={cfg.layoverMin} onChange={(e) => { setCfg({ ...cfg, layoverMin: num(e.target.value, 2, 20) }); }} />
            </label>
          </div>
          <div className="form__row">
            <label className="field">
              <span className="field__label">Интервал передачи от, с</span>
              <input className="input" type="number" min={1} max={60} value={cfg.emissionMinS} onChange={(e) => { setCfg({ ...cfg, emissionMinS: num(e.target.value, 1, 60) }); }} />
            </label>
            <label className="field">
              <span className="field__label">до, с</span>
              <input className="input" type="number" min={cfg.emissionMinS} max={120} value={cfg.emissionMaxS} onChange={(e) => { setCfg({ ...cfg, emissionMaxS: num(e.target.value, cfg.emissionMinS, 120) }); }} />
            </label>
            <label className="field">
              <span className="field__label">Шум ГЛОНАСС/GPS, м</span>
              <input className="input" type="number" min={0} max={50} value={cfg.noiseM} onChange={(e) => { setCfg({ ...cfg, noiseM: num(e.target.value, 0, 50) }); }} />
            </label>
          </div>
          <p className="subhead">Сценарии: доля рейсов, %</p>
          <div className="scenario">
            {SCENARIO.map((s) => (
              <label key={s.key} className="scenario__row">
                <span>{s.label}</span>
                <input className="input" type="number" min={0} max={100} value={cfg.scenario[s.key]} onChange={(e) => { setCfg({ ...cfg, scenario: { ...cfg.scenario, [s.key]: num(e.target.value, 0, 100) } }); }} />
              </label>
            ))}
          </div>
          <button type="button" className="btn btn--primary btn--block" disabled={cfg.routes.length === 0} onClick={() => { demo.restart({ ...cfg, seed: (cfg.seed + 1) >>> 0 }); setCfg(demo.config()); notify.success('Генерация перезапущена', { text: `${String(cfg.vehicles)} ТС на ${String(cfg.routes.length)} маршрутах, история за ${String(cfg.historyMin)} мин. Открытые экраны получат новый снимок.` }); }}>
            Перезапустить генерацию
          </button>
          <p className="caption">Перезапуск строит новый парк и историю за {cfg.historyMin} мин, затем передаёт точки в реальном времени. Открытые экраны получат новый снимок.</p>
        </Card>
        <Card title="Сверка с разметкой генератора" titleId="qa-title">
          <p className="muted">
            Завершённых рейсов: {qa.trips}. Итог совпал с эталоном у {qa.verdictAgree} из {qa.verdictTotal} ({pct(qa.verdictAgree, qa.verdictTotal)}).
          </p>
          <div className="table-wrap">
            <table className="table table--stack">
              <caption className="sr-only">Сверка событий с эталоном</caption>
              <thead>
                <tr>
                  <th scope="col">Событие</th>
                  <th scope="col">Заложено</th>
                  <th scope="col">Найдено</th>
                  <th scope="col">Совпало</th>
                  <th scope="col">Пропущено</th>
                  <th scope="col">Лишние</th>
                  <th scope="col">Полнота</th>
                  <th scope="col">Точность</th>
                </tr>
              </thead>
              <tbody>
                {qa.rows.map((r) => (
                  <tr key={r.kind}>
                    <th scope="row">{r.label}</th>
                    <td data-label="Заложено">{r.injected}</td>
                    <td data-label="Найдено">{r.detected}</td>
                    <td data-label="Совпало">{r.matched}</td>
                    <td data-label="Пропущено">{r.missed}</td>
                    <td data-label="Лишние">{r.extra}</td>
                    <td data-label="Полнота">{pct(r.matched, r.injected)}</td>
                    <td data-label="Точность">{pct(r.detected - r.extra, r.detected)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <p className="subhead">Расхождения итога</p>
          {qa.mismatches.length === 0 ? (
            <p className="muted">Расхождений нет.</p>
          ) : (
            <ul className="attention">
              {qa.mismatches.slice(0, 12).map((m) => (
                <li key={m.tripId}>
                  <a className="attention__item" href={formatRoute(tripRoute(m.tripId))}>
                    <span className="attention__body">
                      <span className="attention__title">
                        {m.vehicleId} · {m.tripId}
                      </span>
                      <span className="attention__meta">
                        эталон: {resultView(m.expected, 'FINISHED').label} · модуль контроля: {resultView(m.actual, 'FINISHED').label}
                      </span>
                    </span>
                  </a>
                </li>
              ))}
            </ul>
          )}
        </Card>
      </div>
    </>
  );
}

/** Показатель генератора. */
function Metric2({ label, value, note, dark = false }: { label: string; value: number; note: string; dark?: boolean }) {
  return (
    <div className={`metric ${dark ? 'metric--dark' : ''}`}>
      <p className="metric__label">{label}</p>
      <p className="metric__value">
        <SpeedNumber value={value} format={(v) => v.toLocaleString('ru-RU')} />
      </p>
      <p className="metric__note">{note}</p>
    </div>
  );
}
