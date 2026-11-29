/**
 * Зоны помех ГЛОНАСС/GPS (диспетчер): круг на карте с интервалом действия и
 * причиной. Центр задаётся щелчком по карте или вводом координат, радиус -
 * числом; список зон с удалением после подтверждения. Сервер исключает
 * точки ГЛОНАСС/GPS внутри зоны и её интервала из доказательств схода, а
 * затронутые рейсы передаёт на решение диспетчера. Итоги действий -
 * всплывающие уведомления, подсказки к полям - у полей формы. Список зон
 * делится вкладками по состоянию (действуют, запланированы, завершились) и
 * выводится по страницам; из предложений системы сначала видны три.
 */
import { useMemo, useState, type SyntheticEvent } from 'react';
import { actionErrorMessage, validLatLon } from '../api/client';
import type { InterferenceZone, ZoneSuggestion } from '../api/types';
import { useLive, useSession } from '../app/context';
import { useAsync } from '../app/useAsync';
import { useLimit, usePaging } from '../app/useLimit';
import { Icon } from '../components/Icon';
import { MapCanvas, type MapMarker, type PolygonLayer } from '../components/MapCanvas';
import { useToast } from '../components/Toasts';
import { Card, Dialog, Empty, ErrorState, Loading, PageHeader, Pager, ShowMore, TabButtons, Tag } from '../components/ui';
import { formatDateTime, formatDistance } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { pageOf } from '../domain/paging';
import { ZONE_REASONS, circlePolygon, emptyZoneForm, suggestionForm, validateZone, zoneInput, zoneKindLabel, zoneState, zoneStateLabel, type ZoneErrors, type ZoneForm, type ZoneState } from '../domain/zones';
import { sortedFleet } from '../live/store';

/** Вкладки списка зон по состоянию. */
const STATE_TABS: { id: '' | ZoneState; label: string }[] = [
  { id: '', label: 'Все' },
  { id: 'active', label: 'Действуют' },
  { id: 'upcoming', label: 'Запланированы' },
  { id: 'expired', label: 'Завершились' },
];

/** Зон на странице списка. */
const ZONES_PAGE = 10;

/** Предложений системы, видимых сразу. */
const SUGGESTIONS_STEP = 3;

/** Экран зон помех. */
export function ZonesScreen() {
  const { client, signOut } = useSession();
  const { state, now } = useLive();
  const notify = useToast();
  const zones = useAsync('zones', (signal) => client.zones(signal));
  const [form, setForm] = useState<ZoneForm>(() => emptyZoneForm(Date.now()));
  const [errors, setErrors] = useState<ZoneErrors>({});
  const [busy, setBusy] = useState(false);
  const [toDelete, setToDelete] = useState<InterferenceZone | null>(null);
  const [deleting, setDeleting] = useState(false);
  const list = useMemo(() => [...(zones.data?.items ?? [])].sort((a, b) => b.from.localeCompare(a.from)), [zones.data]);
  const suggestions = zones.data?.suggestions ?? [];
  const [stateTab, setStateTab] = useState<'' | ZoneState>('');
  const inTab = list.filter((z) => stateTab === '' || zoneState(z, now) === stateTab);
  const paging = usePaging(stateTab, ZONES_PAGE);
  const page = pageOf(inTab.length, paging.page, paging.size);
  const [suggestLimit, moreSuggestions] = useLimit(SUGGESTIONS_STEP, String(suggestions.length));
  const draftLat = Number(form.lat.replace(',', '.'));
  const draftLon = Number(form.lon.replace(',', '.'));
  const draftRadius = Number(form.radius.replace(',', '.'));
  const hasDraft = form.lat !== '' && form.lon !== '' && validLatLon({ lat: draftLat, lon: draftLon }) && draftRadius > 0;
  const polygons: PolygonLayer[] = useMemo(
    () => [
      { id: 'zones', polygons: list.filter((z) => validLatLon(z.center)).map((z) => circlePolygon(z.center, z.radius_m)), fill: '#C4232F', opacity: 0.14, outline: '#C4232F' },
      {
        id: 'suggested',
        polygons: (zones.data?.suggestions ?? []).filter((x) => validLatLon(x.zone.center)).map((x) => circlePolygon(x.zone.center, x.zone.radius_m)),
        fill: '#B7791F',
        opacity: 0.16,
        outline: '#8A5A00',
      },
      { id: 'draft', polygons: hasDraft ? [circlePolygon({ lat: draftLat, lon: draftLon }, draftRadius)] : [], fill: '#5B3FC4', opacity: 0.2, outline: '#5B3FC4' },
    ],
    [list, zones.data, hasDraft, draftLat, draftLon, draftRadius],
  );
  const fleet = useMemo(() => sortedFleet(state.fleet).filter((p) => validLatLon(p.pos)), [state.fleet]);
  const markers: MapMarker[] = useMemo(() => fleet.map((p) => ({ id: p.device_id, lngLat: toLngLat(p.pos), label: p.device_id, description: `ТС ${p.device_id}`, tone: 'active' as const })), [fleet]);
  const fit = useMemo(() => [...fleet.map((p) => toLngLat(p.pos)), ...list.filter((z) => validLatLon(z.center)).map((z) => toLngLat(z.center))], [fleet, list]);

  const set = (patch: Partial<ZoneForm>) => {
    setForm((f) => ({ ...f, ...patch }));
  };
  const adopt = (x: ZoneSuggestion) => {
    set(suggestionForm(x));
    notify.info('Предложение перенесено в форму', { text: 'Проверьте круг на карте и интервал, затем создайте зону.' });
  };
  const submit = (ev: SyntheticEvent) => {
    ev.preventDefault();
    const found = validateZone(form);
    setErrors(found);
    if (Object.keys(found).length > 0) {
      return;
    }
    setBusy(true);
    client.createZone(zoneInput(form)).then(
      () => {
        setBusy(false);
        notify.success('Зона помех создана', { text: 'Затронутые рейсы будут пересчитаны сервером.' });
        setForm(emptyZoneForm(Date.now()));
        zones.reload();
      },
      (err: unknown) => {
        setBusy(false);
        notify.error('Зона помех не создана', { text: actionErrorMessage(err) });
      },
    );
  };
  const remove = () => {
    if (!toDelete) {
      return;
    }
    const reason = toDelete.reason;
    setDeleting(true);
    client.deleteZone(toDelete.id).then(
      () => {
        setDeleting(false);
        setToDelete(null);
        notify.success('Зона помех удалена', { text: `«${reason}»: сервер пересчитает затронутые рейсы.` });
        zones.reload();
      },
      (err: unknown) => {
        setDeleting(false);
        notify.error('Зона помех не удалена', { text: actionErrorMessage(err) });
      },
    );
  };
  const field = (name: keyof ZoneForm) => (errors[name] ? { 'aria-invalid': true, 'aria-describedby': `zone-${name}-error` } : {});
  const errorText = (name: keyof ZoneForm) =>
    errors[name] ? (
      <p className="field__error" id={`zone-${name}-error`}>
        <Icon name="alert" size={16} />
        {errors[name]}
      </p>
    ) : null;

  return (
    <>
      <PageHeader title="Зоны помех ГЛОНАСС/GPS" subtitle="Глушение и подмена: точки в зоне не доказывают ни сход, ни проезд, рейсы уходят на решение диспетчера" />
      <div className="grid-2 zones-layout">
        <div className="stack zones-layout__main">
          <Card title="Карта зон" titleId="zones-map-title" className="card--wide card--map-fill zones-layout__map">
            <MapCanvas
              ariaLabel="Карта зон помех: щелчок задаёт центр новой зоны"
              polygons={polygons}
              markers={markers}
              fit={fit}
              fitKey={fit.length > 0 ? 'zones' : ''}
              height={420}
              onMapClick={([lon, lat]) => {
                set({ lat: lat.toFixed(5), lon: lon.toFixed(5) });
              }}
            />
            <ul className="legend" aria-label="Обозначения карты">
              <li>
                <span className="legend__swatch legend__swatch--zone" aria-hidden="true" />
                Сохранённая зона
              </li>
              <li>
                <span className="legend__swatch legend__swatch--suggested" aria-hidden="true" />
                Предложение системы (групповая подмена)
              </li>
              <li>
                <span className="legend__swatch legend__swatch--draft" aria-hidden="true" />
                Новая зона (щёлкните по карте)
              </li>
            </ul>
          </Card>
          {suggestions.length > 0 ? (
            <Card title="Предложения системы: групповая подмена" titleId="zones-suggest-title" className="zones-layout__more">
              <p className="muted">Несколько ТС одновременно оказались в одной точке вдали от своих маршрутов. Пока диспетчер не подтвердит зону, предложение не влияет на решения.</p>
              <ul className="attention">
                {suggestions.slice(0, suggestLimit).map((x, i) => (
                  <li key={x.zone.id || String(i)} className="suggestion">
                    <span className="attention__icon attention__icon--warn" aria-hidden="true">
                      <Icon name="zone" />
                    </span>
                    <span className="attention__body">
                      <span className="attention__title">
                        {String(x.devices.length)} ТС, {String(x.points)} точек, радиус {formatDistance(x.zone.radius_m)}
                      </span>
                      <span className="attention__meta">
                        {formatDateTime(x.zone.from)} - {formatDateTime(x.zone.to)}; ТС: {x.devices.join(', ')}
                        {x.note ? `; ${x.note}` : ''}
                      </span>
                    </span>
                    <button
                      type="button"
                      className="btn btn--outline btn--sm"
                      onClick={() => {
                        adopt(x);
                      }}
                    >
                      Проверить и подтвердить
                    </button>
                  </li>
                ))}
              </ul>
              <ShowMore shown={Math.min(suggestLimit, suggestions.length)} total={suggestions.length} step={SUGGESTIONS_STEP} onMore={moreSuggestions} noun={['предложения', 'предложений', 'предложений']} />
            </Card>
          ) : null}
          <Card title="Зоны" titleId="zones-list-title" className="zones-layout__more">
            {list.length > 0 ? <TabButtons label="Состояние зон" value={stateTab} onChange={(id) => { setStateTab(id as '' | ZoneState); }} items={STATE_TABS.map((t) => ({ id: t.id, label: `${t.label} · ${String(t.id === '' ? list.length : list.filter((z) => zoneState(z, now) === t.id).length)}` }))} /> : null}
            {list.length > 0 && inTab.length === 0 ? <Empty title="Таких зон нет" text="Выберите другую вкладку." icon="check" /> : null}
            {zones.loading ? <Loading text="Загружаем зоны помех" /> : null}
            {zones.error && !zones.data ? <ErrorState error={zones.error} onRetry={zones.reload} onSignOut={signOut} /> : null}
            {zones.data && list.length === 0 ? <Empty title="Зон нет" text="Создайте зону, если в районе глушат или подменяют ГЛОНАСС/GPS." icon="check" /> : null}
            {inTab.length > 0 ? (
              <div className="table-wrap">
                <table className="table table--stack">
                  <caption className="sr-only">Зоны помех</caption>
                  <thead>
                    <tr>
                      <th scope="col">Причина</th>
                      <th scope="col">Состояние</th>
                      <th scope="col">Интервал</th>
                      <th scope="col">Центр и радиус</th>
                      <th scope="col">Создал</th>
                      <th scope="col">
                        <span className="sr-only">Действия</span>
                      </th>
                    </tr>
                  </thead>
                  <tbody>
                    {inTab.slice(page.from, page.to).map((z) => {
                      const st = zoneState(z, now);
                      return (
                        <tr key={z.id}>
                          <th scope="row">
                            {z.reason}
                            <span className="cell-sub">{zoneKindLabel(z.kind)}</span>
                          </th>
                          <td data-label="Состояние">
                            <Tag tone={st === 'active' ? 'fail' : st === 'upcoming' ? 'warn' : 'neutral'}>{zoneStateLabel(st)}</Tag>
                          </td>
                          <td data-label="Интервал">
                            {formatDateTime(z.from)} - {formatDateTime(z.to)}
                          </td>
                          <td data-label="Центр и радиус">
                            {z.center.lat.toFixed(4)}, {z.center.lon.toFixed(4)}, {formatDistance(z.radius_m)}
                          </td>
                          <td data-label="Создал">
                            {z.created_by === 'auto' ? 'система' : z.created_by || 'нет данных'}
                            <span className="cell-sub">{formatDateTime(z.created_at)}</span>
                          </td>
                          <td>
                            <button
                              type="button"
                              className="btn btn--outline btn--sm"
                              onClick={() => {
                                setToDelete(z);
                              }}
                            >
                              Удалить
                            </button>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            ) : null}
            <Pager page={page} noun={['зоны', 'зон', 'зон']} label="Страницы списка зон" onPage={paging.setPage} onSize={paging.setSize} />
          </Card>
        </div>
        <Card title="Новая зона" titleId="zone-form-title" className="zones-layout__form">
          <form className="form" onSubmit={submit} noValidate>
            <div className="form__row">
              <label className="field">
                <span className="field__label">Широта центра</span>
                <input
                  className="input"
                  inputMode="decimal"
                  value={form.lat}
                  onChange={(e) => {
                    set({ lat: e.target.value });
                  }}
                  {...field('lat')}
                />
              </label>
              <label className="field">
                <span className="field__label">Долгота центра</span>
                <input
                  className="input"
                  inputMode="decimal"
                  value={form.lon}
                  onChange={(e) => {
                    set({ lon: e.target.value });
                  }}
                  {...field('lat')}
                />
              </label>
            </div>
            {errorText('lat')}
            <label className="field">
              <span className="field__label">Радиус, м</span>
              <input
                className="input"
                inputMode="numeric"
                value={form.radius}
                onChange={(e) => {
                  set({ radius: e.target.value });
                }}
                {...field('radius')}
              />
            </label>
            {errorText('radius')}
            <div className="form__row form__row--stack">
              <label className="field">
                <span className="field__label">Действует с</span>
                <input
                  className="input"
                  type="datetime-local"
                  value={form.from}
                  onChange={(e) => {
                    set({ from: e.target.value });
                  }}
                  {...field('from')}
                />
              </label>
              <label className="field">
                <span className="field__label">Действует по</span>
                <input
                  className="input"
                  type="datetime-local"
                  value={form.to}
                  onChange={(e) => {
                    set({ to: e.target.value });
                  }}
                  {...field('to')}
                />
              </label>
            </div>
            {errorText('from')}
            {errorText('to')}
            <fieldset className="presets">
              <legend className="field__label">Готовые причины</legend>
              <div className="presets__list">
                {ZONE_REASONS.map((r) => (
                  <button
                    key={r}
                    type="button"
                    className="preset"
                    onClick={() => {
                      set({ reason: r });
                    }}
                  >
                    {r}
                  </button>
                ))}
              </div>
            </fieldset>
            <label className="field">
              <span className="field__label">Причина (обязательно)</span>
              <textarea
                className="input textarea"
                rows={3}
                maxLength={500}
                value={form.reason}
                onChange={(e) => {
                  set({ reason: e.target.value });
                }}
                {...field('reason')}
              />
            </label>
            {errorText('reason')}
            <button type="submit" className="btn btn--primary btn--block" disabled={busy}>
              <Icon name="zone" size={18} />
              {busy ? 'Сохраняем...' : 'Создать зону'}
            </button>
          </form>
        </Card>
      </div>
      <Dialog
        open={toDelete !== null}
        title="Удалить зону помех?"
        onClose={() => {
          setToDelete(null);
        }}
      >
        <div className="dialog__body">
          <p>Зона «{toDelete?.reason}» перестанет действовать; сервер пересчитает затронутые рейсы. Удаление попадёт в журнал действий.</p>
          <div className="dialog__actions">
            <button
              type="button"
              className="btn btn--outline"
              onClick={() => {
                setToDelete(null);
              }}
            >
              Отмена
            </button>
            <button type="button" className="btn btn--danger" onClick={remove} disabled={deleting}>
              {deleting ? 'Удаляем...' : 'Удалить зону'}
            </button>
          </div>
        </div>
      </Dialog>
    </>
  );
}
