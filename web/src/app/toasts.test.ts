import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { AppNotice } from '../live/notify';
import { MAX_TOASTS, ToastQueue, actionToastAllowed, noticeToast, toastDurationMs, toastRole } from './toasts';

const notice = (over: Partial<AppNotice>): AppNotice => ({ id: 'n1', kind: 'deviation', title: 'Сход с маршрута', text: 'Рейс T1', tripId: 'T1', deviceId: 'SIM-1', at: 0, ...over });

describe('toast queue', () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.setSystemTime(new Date('2026-11-29T10:00:00Z'));
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it('gives each variant its role and display time', () => {
    expect(['success', 'info', 'warning', 'error'].map((v) => toastRole(v as 'success'))).toEqual(['status', 'status', 'alert', 'alert']);
    expect(['success', 'info', 'warning', 'error'].map((v) => toastDurationMs(v as 'success', 'normal'))).toEqual([4000, 4000, 6000, 8000]);
    expect(toastDurationMs('error', 'long')).toBe(16_000);
    expect(toastDurationMs('success', 'sticky')).toBeNull();
  });

  it('dismisses each variant by itself after its time', () => {
    const q = new ToastQueue();
    q.show({ variant: 'success', title: 'ok' });
    q.show({ variant: 'warning', title: 'warn' });
    q.show({ variant: 'error', title: 'err' });
    expect(q.state().items.map((t) => t.title)).toEqual(['err', 'warn', 'ok']);
    vi.advanceTimersByTime(3999);
    expect(q.state().items).toHaveLength(3);
    vi.advanceTimersByTime(1);
    expect(q.state().items.map((t) => t.title)).toEqual(['err', 'warn']);
    vi.advanceTimersByTime(2000);
    expect(q.state().items.map((t) => t.title)).toEqual(['err']);
    vi.advanceTimersByTime(2000);
    expect(q.state().items).toEqual([]);
  });

  it('keeps sticky toasts until closed and closes them on request', () => {
    const q = new ToastQueue();
    const id = q.show({ variant: 'info', title: 'stay', text: 'долго' }, 'sticky');
    vi.advanceTimersByTime(600_000);
    expect(q.state().items.map((t) => t.text)).toEqual(['долго']);
    expect(q.remainingMs(id)).toBeNull();
    q.dismiss(id);
    expect(q.state().items).toEqual([]);
  });

  it('shows at most four toasts, the oldest leaves first', () => {
    const q = new ToastQueue();
    for (let i = 1; i <= MAX_TOASTS + 2; i += 1) {
      q.show({ variant: 'error', title: `t${String(i)}` });
    }
    expect(q.state().items.map((t) => t.title)).toEqual(['t6', 't5', 't4', 't3']);
    vi.advanceTimersByTime(8000);
    expect(q.state().items).toEqual([]);
  });

  it('replaces a toast shown again with the same key and restarts its time', () => {
    const q = new ToastQueue();
    q.show({ variant: 'success', title: 'first', key: 'settings' });
    vi.advanceTimersByTime(3000);
    q.show({ variant: 'success', title: 'second', key: 'settings' });
    expect(q.state().items.map((t) => t.title)).toEqual(['second']);
    vi.advanceTimersByTime(3000);
    expect(q.state().items).toHaveLength(1);
    vi.advanceTimersByTime(1000);
    expect(q.state().items).toEqual([]);
  });

  it('pauses a toast while it is hovered or focused and resumes with the time left', () => {
    const q = new ToastQueue();
    const id = q.show({ variant: 'warning', title: 'paused' });
    const other = q.show({ variant: 'success', title: 'other' });
    vi.advanceTimersByTime(2000);
    q.pause(id, 'pointer');
    q.pause(id, 'focus');
    expect(q.isRunning(id)).toBe(false);
    expect(q.remainingMs(id)).toBe(4000);
    vi.advanceTimersByTime(60_000);
    expect(q.state().items.map((t) => t.id)).toEqual([id]);
    expect(q.state().items.some((t) => t.id === other)).toBe(false);
    q.resume(id, 'pointer');
    expect(q.isRunning(id)).toBe(false);
    q.resume(id, 'focus');
    expect(q.isRunning(id)).toBe(true);
    vi.advanceTimersByTime(3999);
    expect(q.state().items).toHaveLength(1);
    vi.advanceTimersByTime(1);
    expect(q.state().items).toEqual([]);
  });

  it('holds every timer while the tab is hidden', () => {
    const q = new ToastQueue();
    const a = q.show({ variant: 'success', title: 'a' });
    vi.advanceTimersByTime(1000);
    q.hold('hidden');
    const b = q.show({ variant: 'error', title: 'b' });
    vi.advanceTimersByTime(30_000);
    expect(q.state().items.map((t) => t.id)).toEqual([b, a]);
    expect(q.remainingMs(a)).toBe(3000);
    q.release('hidden');
    vi.advanceTimersByTime(3000);
    expect(q.state().items.map((t) => t.id)).toEqual([b]);
    vi.advanceTimersByTime(5000);
    expect(q.state().items).toEqual([]);
  });

  it('notifies subscribers and moves the toasts into the top open dialog', () => {
    const q = new ToastQueue();
    let calls = 0;
    q.subscribe(() => {
      calls += 1;
    });
    q.pushLayer('d1');
    q.pushLayer('d2');
    expect(q.state().layer).toBe('d2');
    q.removeLayer('d2');
    expect(q.state().layer).toBe('d1');
    q.removeLayer('d1');
    expect(q.state().layer).toBeNull();
    q.removeLayer('d1');
    expect(calls).toBe(4);
  });

  it('remembers which toasts were announced until they leave', () => {
    const q = new ToastQueue();
    const id = q.show({ variant: 'info', title: 'once' });
    expect(q.wasAnnounced(id)).toBe(false);
    q.markAnnounced(id);
    expect(q.wasAnnounced(id)).toBe(true);
    q.dismiss(id);
    expect(q.wasAnnounced(id)).toBe(false);
    q.markAnnounced('missing');
    expect(q.wasAnnounced('missing')).toBe(false);
  });

  it('lets problems through but hides confirmations the profile turned off', () => {
    expect(actionToastAllowed('success', { popups: true, noticeLevel: 'all' })).toBe(true);
    expect(actionToastAllowed('success', { popups: false, noticeLevel: 'all' })).toBe(false);
    expect(actionToastAllowed('info', { popups: true, noticeLevel: 'critical' })).toBe(false);
    expect(actionToastAllowed('error', { popups: false, noticeLevel: 'off' })).toBe(true);
    expect(actionToastAllowed('warning', { popups: false, noticeLevel: 'off' })).toBe(true);
  });

  it('turns stream notices into toasts with a link to the trip or vehicle', () => {
    expect(noticeToast(notice({}))).toEqual({ key: 'notice:n1', variant: 'error', title: 'Сход с маршрута', text: 'Рейс T1', action: { label: 'Открыть рейс', href: '#/trips/T1' } });
    expect(noticeToast(notice({ kind: 'link-lost', title: 'Потеря связи с ТС' }))).toMatchObject({ variant: 'warning', action: { label: 'Открыть ТС', href: '#/vehicles/SIM-1' } });
    expect(noticeToast(notice({ kind: 'decision', tripId: null, deviceId: null }))).not.toHaveProperty('action');
  });
});
