/**
 * Журнал действий (диспетчер, инженер данных): кто, что и когда сделал с
 * решениями по рейсам, зонами помех и пересчётами, с причиной. Записи
 * ведёт сервер; экран только показывает их.
 */
import { useSession } from '../app/context';
import { formatRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { Card, Empty, ErrorState, Loading, PageHeader } from '../components/ui';
import { formatDateTime } from '../domain/format';
import { auditActionLabel, auditEntries } from '../domain/summary';
import { resultView } from '../domain/verdict';

/** Число последних записей журнала на экране. */
const AUDIT_LIMIT = 200;

/** Экран журнала действий: последние AUDIT_LIMIT записей, от новых к старым. */
export function AuditScreen() {
  const { client, signOut } = useSession();
  const log = useAsync('audit', async (signal) => auditEntries(await client.audit(AUDIT_LIMIT, signal)));
  return (
    <>
      <PageHeader title="Журнал действий" subtitle="Ручные решения, зоны помех и пересчёты: кто, когда и почему" />
      <Card title="Последние действия" titleId="audit-title">
        {log.loading ? <Loading text="Загружаем журнал" /> : null}
        {log.error && !log.data ? <ErrorState error={log.error} onRetry={log.reload} onSignOut={signOut} /> : null}
        {log.data && log.data.length === 0 ? <Empty title="Действий пока нет" text="Здесь появятся ручные решения, зоны помех и пересчёты." icon="list" /> : null}
        {log.data && log.data.length > 0 ? (
          <div className="table-wrap">
            <table className="table">
              <caption className="sr-only">Журнал действий</caption>
              <thead>
                <tr>
                  <th scope="col">Время</th>
                  <th scope="col">Кто</th>
                  <th scope="col">Действие</th>
                  <th scope="col">Объект</th>
                  <th scope="col">Причина</th>
                </tr>
              </thead>
              <tbody>
                {log.data.map((e) => (
                  <tr key={e.id}>
                    <td>{formatDateTime(e.at)}</td>
                    <th scope="row">
                      {e.actor || 'нет данных'}
                      {e.role ? <span className="cell-sub">{e.role}</span> : null}
                    </th>
                    <td>
                      {auditActionLabel(e.action)}
                      {e.result === 'PASS' || e.result === 'FAIL' ? <span className="cell-sub">{resultView(e.result, 'FINISHED').label}</span> : null}
                    </td>
                    <td>
                      {e.trip_id ? <a href={formatRoute({ name: 'trip', tripId: e.trip_id })}>Рейс {e.trip_id}</a> : e.zone_id ? `Зона ${e.zone_id}` : 'нет данных'}
                    </td>
                    <td>{e.reason || 'нет'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : null}
      </Card>
    </>
  );
}
