/**
 * Правила зачёта (D11): действующая версия и черновик новой версии -
 * формула (A ИЛИ/И B) И C, включение критериев, окна допуска, доля
 * остановок, радиус, порог и удержание схода, профиль данных; проверки
 * перед публикацией; согласование (автор не утверждает свою версию,
 * руководитель видит правила только для чтения) и предпросмотр на
 * завершённых рейсах дня: какие решения изменились бы. Удаление
 * черновика подтверждается в диалоге. Прошлые решения не
 * перезаписываются. Пока сервер не отдаёт правила, экран сообщает об
 * этом. Итоги шагов согласования сообщают всплывающие уведомления,
 * проверки перед публикацией остаются у полей.
 */
import { useState } from "react";
import { actionErrorMessage, isMissingEndpoint } from "../api/client";
import type {
  PolicyBook,
  PolicyDraftInput,
  PolicyVersion,
  Tri,
} from "../api/types";
import { useLive, useSession } from "../app/context";
import { formatRoute, tripRoute } from "../app/router";
import { useAsync } from "../app/useAsync";
import { Icon } from "../components/Icon";
import { useToast } from "../components/Toasts";
import {
  Badge,
  Card,
  Dialog,
  Empty,
  ErrorState,
  Loading,
  Notice,
  PageHeader,
  Segmented,
} from "../components/ui";
import { formatDateTime } from "../domain/format";
import { resultView } from "../domain/verdict";

/** Профили данных: порог схода по умолчанию. */
const PROFILES: { id: string; label: string; threshold: number }[] = [
  { id: "CTRL-RZV", label: "CTRL-RZV (100 м)", threshold: 100 },
  { id: "SIM-RNIS", label: "SIM-RNIS (150 м)", threshold: 150 },
];

/** Изменяемые поля версии v. */
function draftOf(v: PolicyVersion): PolicyDraftInput {
  return {
    combine: v.combine,
    checkpoint_enabled: v.checkpoint_enabled,
    stop_enabled: v.stop_enabled,
    early_tolerance_s: v.early_tolerance_s,
    late_tolerance_s: v.late_tolerance_s,
    stop_min_pct: v.stop_min_pct,
    stop_radius_m: v.stop_radius_m,
    trace_threshold_m: v.trace_threshold_m,
    trace_hold_s: v.trace_hold_s,
    trace_min_points: v.trace_min_points,
    profile: v.profile,
  };
}

/** Итог рейса словом для предпросмотра: "Зачёт", "Незачёт", "Не определён". */
function resultWord(r: Tri): string {
  return resultView(r, "FINISHED").label;
}

/** Подпись состояния версии. */
function stateLabel(v: PolicyVersion): string {
  return v.state === "review"
    ? "На согласовании"
    : v.state === "draft"
      ? "Черновик"
      : v.state === "active"
        ? "Действует"
        : "В архиве";
}

/** Числовое поле правил с единицей и подсказкой «как в vN» или «изменено». */
function NumField({
  label,
  unit,
  value,
  base,
  scale = 1,
  disabled,
  onChange,
}: {
  label: string;
  unit: string;
  value: number;
  base: number;
  scale?: number;
  disabled: boolean;
  onChange: (v: number) => void;
}) {
  const changed = value !== base;
  return (
    <label className="field">
      <span className="field__label">{label}</span>
      <span className="input-unit">
        <input
          className="input"
          type="number"
          inputMode="numeric"
          value={Math.round((value / scale) * 100) / 100}
          disabled={disabled}
          onChange={(e) => {
            const n = Number(e.target.value);
            if (Number.isFinite(n)) {
              onChange(Math.round(n * scale));
            }
          }}
        />
        <span className="input-unit__suffix">{unit}</span>
      </span>
      {changed ? (
        <span className="field__hint field__hint--changed">
          было {String(Math.round((base / scale) * 100) / 100)} {unit}
        </span>
      ) : null}
    </label>
  );
}

/** Экран правил зачёта. */
export function PoliciesScreen() {
  const { client, caps, signOut } = useSession();
  const { now } = useLive();
  const notify = useToast();
  const book = useAsync("policy-book", (signal) => client.policy(signal));
  const me = useAsync("me", (signal) => client.me(signal));
  const [form, setForm] = useState<PolicyDraftInput | null>(null);
  const [versions, setVersions] = useState(false);
  const [changes, setChanges] = useState(false);
  const [discard, setDiscard] = useState(false);
  const [data, setData] = useState<PolicyBook | null>(null);
  const current = data ?? book.data;
  const draft = current?.draft ?? null;
  const day = new Date(now).toLocaleDateString("sv");
  const preview = useAsync(
    `policy-preview:${draft ? `${String(draft.version)}:${JSON.stringify(draftOf(draft))}` : "none"}`,
    (signal) =>
      draft ? client.policyPreview(day, signal) : Promise.resolve(null),
  );
  if (book.loading) {
    return <Loading text="Загружаем правила зачёта" />;
  }
  if (book.error && isMissingEndpoint(book.error)) {
    return (
      <>
        <PageHeader
          title="Правила зачёта"
          subtitle="Формула (A ИЛИ B) И C, окна допуска, порог и удержание схода"
        />
        <Card label="Правила зачёта">
          <Empty
            title="Сервер пока не передаёт правила зачёта"
            text="Номер и версия действующих правил видны в карточке каждого рейса. Просмотр и согласование изменений появятся, когда API начнёт отдавать правила."
            icon="policy"
          />
        </Card>
      </>
    );
  }
  if (!current) {
    return book.error ? (
      <ErrorState
        error={book.error}
        onRetry={book.reload}
        onSignOut={signOut}
      />
    ) : null;
  }
  const active = current.active;
  const editable = caps.role === "dispatcher" && draft?.state !== "review";
  const f = form ?? (draft ? draftOf(draft) : draftOf(active));
  const set = (patch: Partial<PolicyDraftInput>) => {
    setForm({ ...f, ...patch });
  };
  const run = (p: Promise<PolicyBook>, done: string) => {
    p.then(
      (b) => {
        setData(b);
        setForm(null);
        notify.success(done, {
          text: "Прошлые решения рейсов не перезаписываются.",
        });
      },
      (err: unknown) => {
        notify.error("Сервер не принял изменение правил", {
          text: actionErrorMessage(err),
        });
      },
    );
  };
  const checks = [
    !f.checkpoint_enabled && !f.stop_enabled
      ? "Оба критерия A и B выключены - публикация запрещена."
      : "",
    f.trace_threshold_m < 50
      ? "Порог схода меньше 50 м: шум ГЛОНАСС/GPS даст ложные сходы."
      : "",
  ].filter((s) => s !== "");
  const view = draft ?? active;
  const ownDraft =
    draft !== null && me.data !== null && me.data.name === draft.author;
  const p = preview.data;
  const example = p?.changed[0];
  return (
    <>
      <PageHeader
        title="Правила зачёта"
        subtitle={
          draft
            ? `Версия v${String(draft.version)} ${draft.state === "review" ? "на согласовании" : "в черновике"} и сравнение с действующей v${String(active.version)} на тех же ГЛОНАСС/GPS-данных`
            : `Действующая версия v${String(active.version)}`
        }
      />
      <div className="grid-policy grid-policy--sticky">
        <Card title="Параметры зачёта" titleId="policy-title">
          <p className="muted policy-meta">
            Версия {view.version} · {view.author} ·{" "}
            {formatDateTime(view.created_at).slice(0, 11)}
            {view.effective_from
              ? ` · действует с ${new Date(view.effective_from).toLocaleDateString("ru-RU")}`
              : ""}
          </p>
          <div className="row">
            <Badge
              tone={
                view.state === "review"
                  ? "warning"
                  : view.state === "active"
                    ? "success"
                    : "neutral"
              }
            >
              {stateLabel(view)}
            </Badge>
            {draft ? (
              <Badge>
                Действует v{active.version}
                {active.approved_by
                  ? ` · утвердил ${active.approved_by} ${formatDateTime(active.approved_at).slice(0, 11)}`
                  : ""}
              </Badge>
            ) : null}
          </div>
          <div className="formula">
            Формула: (A
            <Segmented
              label="Объединение A и B"
              value={f.combine}
              onChange={(id) => {
                if (editable) {
                  set({ combine: id === "AND" ? "AND" : "OR" });
                }
              }}
              items={[
                { id: "OR", label: "ИЛИ" },
                { id: "AND", label: "И" },
              ]}
            />
            B) И C
          </div>
          <section className="policy-group" aria-label="Критерий A">
            <label className="switch">
              <input
                type="checkbox"
                role="switch"
                checked={f.checkpoint_enabled}
                disabled={!editable}
                onChange={() => {
                  set({ checkpoint_enabled: !f.checkpoint_enabled });
                }}
              />
              A · Контрольные пункты
            </label>
            <p className="muted">
              Первая и последняя остановка каждого направления, окно допуска как
              у остановок.
            </p>
          </section>
          <section className="policy-group" aria-label="Критерий B">
            <label className="switch">
              <input
                type="checkbox"
                role="switch"
                checked={f.stop_enabled}
                disabled={!editable}
                onChange={() => {
                  set({ stop_enabled: !f.stop_enabled });
                }}
              />
              B · Остановки
            </label>
            <div className="policy-fields">
              <NumField
                label="Раннее прибытие"
                unit="мин"
                scale={60}
                value={f.early_tolerance_s}
                base={active.early_tolerance_s}
                disabled={!editable}
                onChange={(v) => {
                  set({ early_tolerance_s: v });
                }}
              />
              <NumField
                label="Опоздание"
                unit="мин"
                scale={60}
                value={f.late_tolerance_s}
                base={active.late_tolerance_s}
                disabled={!editable}
                onChange={(v) => {
                  set({ late_tolerance_s: v });
                }}
              />
              <NumField
                label="Остановок в окне"
                unit="%"
                value={f.stop_min_pct}
                base={active.stop_min_pct}
                disabled={!editable}
                onChange={(v) => {
                  set({ stop_min_pct: v });
                }}
              />
              <NumField
                label="Радиус посещения"
                unit="м"
                value={f.stop_radius_m}
                base={active.stop_radius_m}
                disabled={!editable}
                onChange={(v) => {
                  set({ stop_radius_m: v });
                }}
              />
            </div>
          </section>
          <section className="policy-group" aria-label="Критерий C">
            <p className="subhead">C · Трасса, всегда включена</p>
            <div className="policy-fields">
              <NumField
                label="Порог схода"
                unit="м"
                value={f.trace_threshold_m}
                base={active.trace_threshold_m}
                disabled={!editable}
                onChange={(v) => {
                  set({ trace_threshold_m: v });
                }}
              />
              <NumField
                label="Сход дольше"
                unit="с"
                value={f.trace_hold_s}
                base={active.trace_hold_s}
                disabled={!editable}
                onChange={(v) => {
                  set({ trace_hold_s: v });
                }}
              />
              <NumField
                label="Точек за порогом"
                unit="шт."
                value={f.trace_min_points}
                base={active.trace_min_points}
                disabled={!editable}
                onChange={(v) => {
                  set({ trace_min_points: v });
                }}
              />
              <label className="field">
                <span className="field__label">Профиль данных</span>
                <select
                  className="input"
                  value={f.profile}
                  disabled={!editable}
                  onChange={(e) => {
                    const pr = PROFILES.find((x) => x.id === e.target.value);
                    set({
                      profile: e.target.value,
                      ...(pr ? { trace_threshold_m: pr.threshold } : {}),
                    });
                  }}
                >
                  {PROFILES.map((x) => (
                    <option key={x.id} value={x.id}>
                      {x.label}
                    </option>
                  ))}
                </select>
              </label>
            </div>
          </section>
          {checks.map((c) => (
            <p key={c} className="field__error">
              <Icon name="alert" size={16} />
              {c}
            </p>
          ))}
          {caps.role === "dispatcher" ? (
            <div className="actions-col">
              {editable ? (
                <button
                  type="button"
                  className="btn btn--primary"
                  disabled={checks.length > 0}
                  onClick={() => {
                    run(
                      client.savePolicyDraft(f),
                      draft
                        ? "Черновик правил сохранён"
                        : "Черновик правил создан",
                    );
                  }}
                >
                  {draft ? "Сохранить черновик" : "Создать черновик"}
                </button>
              ) : null}
              {draft?.state === "draft" ? (
                <button
                  type="button"
                  className="btn btn--outline"
                  onClick={() => {
                    run(
                      client.policyDraftAction("submit"),
                      "Версия отправлена на согласование",
                    );
                  }}
                >
                  Отправить на согласование
                </button>
              ) : null}
              {draft?.state === "review" ? (
                <button
                  type="button"
                  className="btn btn--outline"
                  onClick={() => {
                    run(
                      client.policyDraftAction("withdraw"),
                      "Версия отозвана с согласования",
                    );
                  }}
                >
                  Отозвать с согласования
                </button>
              ) : null}
              {draft?.state === "review" ? (
                <button
                  type="button"
                  className="btn btn--outline"
                  disabled={ownDraft}
                  aria-describedby={
                    ownDraft ? "policy-approve-note" : undefined
                  }
                  onClick={() => {
                    run(
                      client.policyDraftAction("approve"),
                      "Версия правил утверждена",
                    );
                  }}
                >
                  Утвердить
                </button>
              ) : null}
              {draft?.state === "review" && ownDraft ? (
                <p className="caption" id="policy-approve-note">
                  Вы автор этой версии: утвердить её может другой диспетчер.
                </p>
              ) : null}
              {draft ? (
                <button
                  type="button"
                  className="btn btn--danger-outline"
                  onClick={() => {
                    setDiscard(true);
                  }}
                >
                  Удалить черновик
                </button>
              ) : null}
            </div>
          ) : (
            <Notice>
              Роль «{caps.label}» видит правила только для чтения.
            </Notice>
          )}
        </Card>
        <Card title="Предпросмотр на наборе" titleId="preview-title">
          {!draft ? (
            <p className="muted">
              Создайте черновик: предпросмотр покажет, какие решения завершённых
              рейсов дня изменились бы по новым правилам.
            </p>
          ) : null}
          {draft && preview.loading ? (
            <Loading text="Пересчитываем рейсы дня по черновику" />
          ) : null}
          {p ? (
            <>
              <p className="card__title">
                Набор {new Date(p.date).toLocaleDateString("ru-RU").slice(0, 5)}{" "}
                · изменится {p.changed.length} из {p.total}
              </p>
              {example ? (
                <>
                  <div className="compare">
                    <div>
                      <p className="caption">
                        Рейс {example.vehicle_id} · v{active.version}
                      </p>
                      <p
                        className={`subhead ${example.before === "FAIL" ? "text-fail" : "text-pass"}`}
                      >
                        {resultWord(example.before)}
                      </p>
                    </div>
                    <Icon name="forward" size={24} />
                    <div>
                      <p className="caption">
                        Рейс {example.vehicle_id} · v{draft?.version ?? ""}
                      </p>
                      <p
                        className={`subhead ${example.after === "FAIL" ? "text-fail" : "text-pass"}`}
                      >
                        {resultWord(example.after)}
                      </p>
                    </div>
                  </div>
                  <hr className="divider" />
                  <p className="subhead">
                    Изменятся:{" "}
                    {p.changed
                      .slice(0, 3)
                      .map((c) => `${c.vehicle_id} (${c.reason})`)
                      .join(", ")}
                  </p>
                </>
              ) : (
                <p className="muted">
                  Ни одно решение завершённых рейсов дня не изменится.
                </p>
              )}
              <p className="muted">
                Новая версия действует для рейсов с даты вступления; прошлые
                решения не перезаписываются.
              </p>
            </>
          ) : null}
          <Notice>
            Утверждает другой диспетчер, не автор версии. Руководитель видит
            правила только для чтения.
          </Notice>
          <button
            type="button"
            className="btn btn--primary btn--block"
            disabled={!p || p.changed.length === 0}
            onClick={() => {
              setChanges(true);
            }}
          >
            Открыть список изменённых решений
          </button>
          <button
            type="button"
            className="btn btn--outline btn--block"
            onClick={() => {
              setVersions(true);
            }}
          >
            Версии правил
          </button>
        </Card>
      </div>
      <Dialog
        open={changes}
        wide
        title="Изменённые решения"
        onClose={() => {
          setChanges(false);
        }}
      >
        <div className="dialog__body">
          <ul className="attention">
            {(p?.changed ?? []).map((c) => (
              <li key={c.trip_id}>
                <a
                  className="attention__item"
                  href={formatRoute(tripRoute(c.trip_id))}
                >
                  <span className="attention__body">
                    <span className="attention__title">
                      {c.vehicle_id} · {c.trip_id}
                    </span>
                    <span className="attention__meta">
                      {resultWord(c.before)} {"->"} {resultWord(c.after)} ·{" "}
                      {c.reason}
                    </span>
                  </span>
                </a>
              </li>
            ))}
          </ul>
        </div>
      </Dialog>
      <Dialog
        open={discard}
        title={`Удалить черновик v${String(draft?.version ?? "")}?`}
        onClose={() => {
          setDiscard(false);
        }}
      >
        <div className="dialog__body">
          <p>
            Черновик и его изменения будут удалены. Действующая версия v
            {active.version} и прошлые решения не изменятся.
          </p>
          <div className="dialog__actions">
            <button
              type="button"
              className="btn btn--outline"
              onClick={() => {
                setDiscard(false);
              }}
            >
              Оставить черновик
            </button>
            <button
              type="button"
              className="btn btn--danger"
              onClick={() => {
                setDiscard(false);
                run(
                  client.policyDraftAction("discard"),
                  "Черновик правил удалён",
                );
              }}
            >
              Удалить черновик
            </button>
          </div>
        </div>
      </Dialog>
      <Dialog
        open={versions}
        title="Версии правил"
        onClose={() => {
          setVersions(false);
        }}
      >
        <div className="dialog__body">
          <ul className="attention">
            {[...current.versions, ...(draft ? [draft] : [])]
              .reverse()
              .map((v) => (
                <li
                  key={`${String(v.version)}-${v.state}`}
                  className="attention__item"
                >
                  <span className="attention__body">
                    <span className="attention__title">
                      v{v.version} · {stateLabel(v)}
                    </span>
                    <span className="attention__meta">
                      {v.author} · {formatDateTime(v.created_at)} · порог{" "}
                      {v.trace_threshold_m} м · удержание {v.trace_hold_s} с ·
                      окно -{Math.round(v.early_tolerance_s / 60)}/+
                      {Math.round(v.late_tolerance_s / 60)} мин
                    </span>
                  </span>
                </li>
              ))}
          </ul>
        </div>
      </Dialog>
    </>
  );
}
