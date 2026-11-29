/**
 * Журнал действий (D25): ручные решения, их отмена, пересчёты, зоны помех
 * и загрузка поздней истории с фильтрами периода, действия, пользователя
 * и объекта. Таблица «История изменений»: время, кто (имя и роль), действие,
 * объект и итог, причина (отказ в доступе - по-русски, с путём запроса);
 * на телефоне строки таблицы показываются карточками. Журнал только
 * дополняется: прежние решения не перезаписываются. Длинный журнал
 * выводится по страницам (по 20, размер меняется), фильтры видны при
 * прокрутке. Доступен диспетчеру и
 * инженеру данных.
 */
import { useState } from 'react';
import { useLive, useSession } from '../app/context';
import { formatRoute, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { usePaging } from '../app/useLimit';
import { Card, Empty, ErrorState, FilterSelect, Loading, Notice, PageHeader, Pager } from '../components/ui';
import { formatDateTime, timeZoneLabel } from '../domain/format';
import { DEFAULT_PAGE_SIZE, pageOf } from '../domain/paging';
import { auditActionLabel, auditEntries, auditReasonText } from '../domain/summary';
import { resultView } from '../domain/verdict';

/** Наибольшее число записей журнала на экране. */
const AUDIT_LIMIT = 200;

/** Действие журнала «отказ в доступе»: объект - запрос к API, а не период. */
const DENIED = 'access.denied';

/** Подписи ролей в журнале. */
const ROLES: Record<string, string> = { dispatcher: 'диспетчер', manager: 'руководитель', viewer: 'руководитель', engineer: 'инженер данных', ingest: 'источник телематики', system: 'система' };

/** Экран журнала действий. */
export function AuditScreen() {
  const { client, signOut } = useSession();
  const { now } = useLive();
  const log = useAsync('audit', async (signal) => auditEntries(await client.audit(AUDIT_LIMIT, signal)));
  const [period, setPeriod] = useState('');
  const [action, setAction] = useState('');
  const [actor, setActor] = useState('');
  const [object, setObject] = useState('');
  const today = new Date(now).toLocaleDateString('sv');
  const items = (log.data ?? []).filter(
    (e) =>
      (period === 'all' || new Date(e.at).toLocaleDateString('sv') === today) &&
      (action === '' || e.action === action) &&
      (actor === '' || e.actor === actor) &&
      (object === '' || (object === 'trip' ? e.trip_id !== '' : object === 'zone' ? e.zone_id !== '' : e.trip_id === '' && e.zone_id === '' && e.action !== DENIED)),
  );
  const paging = usePaging([period, action, actor, object].join('|'), DEFAULT_PAGE_SIZE);
  const page = pageOf(items.length, paging.page, paging.size);
  const actions = [...new Set((log.data ?? []).map((e) => e.action))];
  const actors = [...new Set((log.data ?? []).map((e) => e.actor))].filter((a) => a !== '');
  return (
    <>
      <PageHeader title="Журнал действий" subtitle={`Ручные решения, пересчёты и зоны помех · время местное, ${timeZoneLabel(new Date(now))}`} />
      <div className="toolbar__group toolbar--sticky" role="group" aria-label="Фильтры журнала">
        <FilterSelect label="Период" value={period} onChange={setPeriod} options={[{ value: '', label: 'Сегодня' }, { value: 'all', label: 'Все записи' }]} />
        <FilterSelect label="Действие" value={action} onChange={setAction} options={[{ value: '', label: 'Все' }, ...actions.map((a) => ({ value: a, label: auditActionLabel(a) }))]} />
        <FilterSelect label="Пользователь" value={actor} onChange={setActor} keepCase={actor !== ''} options={[{ value: '', label: 'Все' }, ...actors.map((a) => ({ value: a, label: a }))]} />
        <FilterSelect label="Объект" value={object} onChange={setObject} options={[{ value: '', label: 'Все' }, { value: 'trip', label: 'Рейсы' }, { value: 'zone', label: 'Зоны помех' }, { value: 'range', label: 'Периоды' }]} />
      </div>
      <Card title="История изменений" titleId="audit-title">
        {log.loading ? <Loading text="Загружаем журнал" /> : null}
        {log.error ? <ErrorState error={log.error} onRetry={log.reload} onSignOut={signOut} /> : null}
        {log.data && items.length === 0 ? <Empty title="Записей нет" text={log.data.length === 0 ? 'Ручных решений, пересчётов и изменений зон ещё не было.' : 'Измените период или фильтры.'} icon="list" /> : null}
        {items.length > 0 ? (
          <div className="table-wrap">
            <table className="table table--stack">
              <caption className="sr-only">История изменений</caption>
              <thead>
                <tr>
                  <th scope="col">Время ({timeZoneLabel(new Date(now))})</th>
                  <th scope="col">Кто</th>
                  <th scope="col">Действие</th>
                  <th scope="col">Объект · итог</th>
                  <th scope="col">Причина</th>
                </tr>
              </thead>
              <tbody>
                {items.slice(page.from, page.to).map((e) => (
                  <tr key={e.id}>
                    <th scope="row">{formatDateTime(e.at)}</th>
                    <td data-label="Кто">
                      {e.actor || 'нет данных'}
                      <span className="cell-sub">{ROLES[e.role] ?? e.role}</span>
                    </td>
                    <td data-label="Действие">{auditActionLabel(e.action)}</td>
                    <td data-label="Объект · итог">
                      {e.trip_id ? <a href={formatRoute(tripRoute(e.trip_id))}>Рейс {e.trip_id}</a> : e.zone_id ? `Зона ${e.zone_id}` : e.action === DENIED ? 'запрос к API' : 'период'}
                      {e.result === 'PASS' || e.result === 'FAIL' ? <span className="cell-sub">{resultView(e.result, 'FINISHED').label}</span> : null}
                    </td>
                    <td data-label="Причина">{auditReasonText(e.action, e.reason) || '-'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}
        <Pager page={page} noun={['записи', 'записей', 'записей']} label="Страницы журнала" onPage={paging.setPage} onSize={paging.setSize} />
        <Notice tone="danger">История сохраняет автора, время и основание. Предыдущее решение не перезаписывается.</Notice>
      </Card>
    </>
  );
}
