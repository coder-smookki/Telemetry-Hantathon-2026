/// <reference types="node" />
import { execFileSync } from 'node:child_process';
import { existsSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';
import type { DaySummary } from '../api/types';
import { aggregatePeriod, delta, emptyCounts, failReasons, passRate, previousRange, summaryBook, type SummaryCounts } from './summary';
import { columnName, crc32, excelDate, xlsxBook, zipStore } from './xlsx';

/** Python с openpyxl из общего окружения для документов этого компьютера. */
const PYTHON = '/Users/smokkkkiiii/.cache/codex-runtimes/codex-primary-runtime/dependencies/python/bin/python3';

/** Сводка дня с нулями, кроме заданных счётчиков, и маршрутами routes. */
function day(date: string, c: Partial<SummaryCounts>, routes: [string, Partial<SummaryCounts>][] = []): DaySummary {
  return { date, ...emptyCounts(), ...c, routes: routes.map(([route, rc]) => ({ route, ...emptyCounts(), ...rc })) };
}

/** Файлы ZIP-архива zip: имя, содержимое и CRC-32 из локального заголовка. */
function unzip(zip: Uint8Array): { name: string; data: Uint8Array; crc: number }[] {
  const view = new DataView(zip.buffer, zip.byteOffset, zip.byteLength);
  const out: { name: string; data: Uint8Array; crc: number }[] = [];
  let at = 0;
  while (view.getUint32(at, true) === 0x04034b50) {
    const crc = view.getUint32(at + 14, true);
    const size = view.getUint32(at + 18, true);
    const nameLen = view.getUint16(at + 26, true);
    const name = new TextDecoder().decode(zip.subarray(at + 30, at + 30 + nameLen));
    const data = zip.subarray(at + 30 + nameLen, at + 30 + nameLen + size);
    out.push({ name, data, crc });
    at += 30 + nameLen + size;
  }
  return out;
}

/** Сводка трёх дней: два маршрута, день без ответа и незачёты разных корзин. */
function period() {
  return aggregatePeriod(
    { from: '2026-11-26', to: '2026-11-28' },
    new Map([
      ['2026-11-26', day('2026-11-26', { trips_total: 1200, passed: 1000, failed: 150, failed_proven: 90, failed_data: 40, failed_manual: 5, final: 1150, deviations: 30 }, [['12', { trips_total: 700, passed: 650, failed: 50 }], ['=3', { trips_total: 500, passed: 350, failed: 100 }]])],
      ['2026-11-28', day('2026-11-28', { trips_total: 10, passed: 6, failed: 4, failed_proven: 4 }, [['12', { trips_total: 10, passed: 6, failed: 4 }]])],
    ]),
  );
}

describe('period report', () => {
  it('compares with the previous period of the same length', () => {
    expect(previousRange({ from: '2026-11-26', to: '2026-11-28' })).toEqual({ from: '2026-11-23', to: '2026-11-25' });
    expect(previousRange({ from: '2026-11-01', to: '2026-11-01' })).toEqual({ from: '2026-10-31', to: '2026-10-31' });
    expect(delta(10, 7)).toBe(3);
    expect(delta(0.5, 0.75)).toBe(-0.25);
    expect(delta(null, 3)).toBeNull();
    expect(delta(4, null)).toBeNull();
    expect(passRate({ passed: 3, failed: 1 })).toBe(0.75);
    expect(passRate({ passed: 0, failed: 0 })).toBeNull();
  });

  it('splits «Незачёт» by server bucket and keeps per-route days', () => {
    const s = period();
    const reasons = failReasons(s.totals);
    expect(reasons.map((r) => [r.key, r.count])).toEqual([
      ['proven', 94],
      ['data', 40],
      ['config', 0],
      ['manual', 5],
      ['provisional', 15],
    ]);
    expect(reasons.reduce((n, r) => n + r.count, 0)).toBe(s.totals.failed);
    expect(s.routeDays['12']?.map((c) => c?.trips_total ?? null)).toEqual([700, null, 10]);
    expect(s.routeDays['=3']?.map((c) => c?.trips_total ?? null)).toEqual([500, null, null]);
  });
});

describe('xlsx writer', () => {
  it('writes a store-only ZIP with valid checksums', () => {
    expect(crc32(new TextEncoder().encode('123456789'))).toBe(0xcbf43926);
    const files = unzip(zipStore([{ name: 'a.txt', data: new TextEncoder().encode('привет') }]));
    expect(files.map((f) => f.name)).toEqual(['a.txt']);
    expect(new TextDecoder().decode(files[0]?.data)).toBe('привет');
    expect(columnName(0)).toBe('A');
    expect(columnName(25)).toBe('Z');
    expect(columnName(26)).toBe('AA');
    expect(excelDate('1900-03-01')).toBe(61);
    expect(excelDate('2026-11-28')).toBe(46354);
  });

  it('builds the summary book with typed cells, styles and frozen headers', () => {
    const s = period();
    const book = xlsxBook(summaryBook(s, null, '28.11.2026, 10:00 (UTC+5)'));
    const files = unzip(book);
    for (const f of files) {
      expect(crc32(f.data)).toBe(f.crc);
    }
    const names = files.map((f) => f.name);
    expect(names).toEqual(['[Content_Types].xml', '_rels/.rels', 'xl/workbook.xml', 'xl/_rels/workbook.xml.rels', 'xl/styles.xml', 'xl/worksheets/sheet1.xml', 'xl/worksheets/sheet2.xml', 'xl/worksheets/sheet3.xml', 'xl/sharedStrings.xml']);
    const text = (n: string) => new TextDecoder().decode(files.find((f) => f.name === n)?.data);
    expect(text('xl/workbook.xml')).toContain('<sheet name="Итоги" sheetId="1" r:id="rId1"/>');
    const days = text('xl/worksheets/sheet2.xml');
    expect(days).toContain('state="frozen"');
    expect(days).toContain(`<c r="A2" s="4"><v>${String(excelDate('2026-11-26'))}</v></c>`);
    expect(days).toContain('<c r="B2" s="2"><v>1200</v></c>');
    expect(text('xl/sharedStrings.xml')).toContain('<t xml:space="preserve">=3</t>');
    expect(text('xl/worksheets/sheet3.xml')).not.toContain('<f>');
  });

  it.skipIf(!existsSync(PYTHON))('opens in openpyxl with numbers, dates and formats intact', () => {
    const dir = mkdtempSync(join(tmpdir(), 'tl-xlsx-'));
    const file = join(dir, 'book.xlsx');
    writeFileSync(file, xlsxBook(summaryBook(period(), period(), '28.11.2026, 10:00')));
    const script = [
      'import json, sys, openpyxl',
      'wb = openpyxl.load_workbook(sys.argv[1])',
      'd = wb["По дням"]; r = wb["По маршрутам"]; t = wb["Итоги"]',
      'print(json.dumps({"sheets": wb.sheetnames, "freeze": d.freeze_panes, "a2": d["A2"].value.isoformat(), "a2fmt": d["A2"].number_format,',
      ' "b2": d["B2"].value, "b2fmt": d["B2"].number_format, "e2": d["E2"].value, "e2fmt": d["E2"].number_format, "a3": d["A3"].value.isoformat(), "b3": d["B3"].value,',
      ' "head": d["A1"].value, "bold": d["A1"].font.b, "fill": d["A1"].fill.fgColor.rgb, "total": d["A5"].value, "totalB": d["B5"].value,',
      ' "route": r["A2"].value, "width": r.column_dimensions["A"].width, "kpi": t["A7"].value, "kpiv": t["B7"].value, "filter": d.auto_filter.ref}))',
    ].join('\n');
    const out = JSON.parse(execFileSync(PYTHON, ['-I', '-c', script, file], { encoding: 'utf8' })) as Record<string, unknown>;
    expect(out).toMatchObject({
      sheets: ['Итоги', 'По дням', 'По маршрутам'],
      freeze: 'A2',
      a2: '2026-11-26T00:00:00',
      a2fmt: 'dd.mm.yyyy',
      b2: 1200,
      b2fmt: '#,##0',
      e2: 1000 / 1150,
      e2fmt: '0.0\\ %',
      a3: '2026-11-27T00:00:00',
      b3: 'нет ответа сервера',
      head: 'Дата',
      bold: true,
      fill: 'FFEDEDEA',
      total: 'Итого',
      totalB: 1210,
      route: '=3',
      width: 14,
      kpi: 'Рейсов',
      kpiv: 1210,
      filter: 'A1:K5',
    });
  });
});
