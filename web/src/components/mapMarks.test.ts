import { describe, expect, it } from 'vitest';
import { collidingLabels, diamondImage } from './mapMarks';

const pixel = (img: ReturnType<typeof diamondImage>, x: number, y: number) => Array.from(img.data.slice((y * img.width + x) * 4, (y * img.width + x) * 4 + 4));

describe('checkpoint diamond image', () => {
  it('is square, centred and symmetric so the icon centre is the map point', () => {
    const img = diamondImage(8, '#1F1F1F', '#FFFFFF', 2, 2);
    expect(img.width).toBe(img.height);
    expect(img.width % 2).toBe(0);
    expect(img.data).toHaveLength(img.width * img.height * 4);
    const n = img.width;
    for (let y = 0; y < n; y++) {
      for (let x = 0; x < n; x++) {
        const a = pixel(img, x, y);
        expect(pixel(img, n - 1 - x, y)).toEqual(a);
        expect(pixel(img, x, n - 1 - y)).toEqual(a);
        expect(pixel(img, y, x)).toEqual(a);
      }
    }
  });

  it('has the fill colour inside, the stroke colour at the edge and transparent corners', () => {
    const img = diamondImage(8, '#1F1F1F', '#FFFFFF', 2, 1);
    const c = img.width / 2;
    expect(pixel(img, c, c)).toEqual([0x1f, 0x1f, 0x1f, 255]);
    expect(pixel(img, c - 7, c)).toEqual([255, 255, 255, 255]);
    expect(pixel(img, 0, 0)[3]).toBe(0);
    expect(pixel(img, img.width - 1, img.height - 1)[3]).toBe(0);
  });
});

describe('vehicle label collisions', () => {
  it('keeps the more important of two overlapping labels', () => {
    const hidden = collidingLabels([
      { id: 'a', x: 100, y: 100, w: 60, h: 26, priority: 1 },
      { id: 'b', x: 100, y: 128, w: 60, h: 26, priority: 3 },
      { id: 'c', x: 300, y: 100, w: 60, h: 26, priority: 1 },
    ]);
    expect([...hidden]).toEqual(['a']);
  });

  it('never lets a label cover the dot of another vehicle', () => {
    const hidden = collidingLabels([
      { id: 'a', x: 100, y: 100, w: 60, h: 26, priority: 1 },
      { id: 'b', x: 120, y: 100, w: 60, h: 26, priority: 1 },
    ]);
    expect([...hidden].sort()).toEqual(['a', 'b']);
  });

  it('places labels of equal importance in the given order and shows all of them when there is room', () => {
    const stacked = [
      { id: 'a', x: 100, y: 100, w: 60, h: 26, priority: 1 },
      { id: 'b', x: 100, y: 125, w: 60, h: 26, priority: 1 },
    ];
    expect([...collidingLabels(stacked)]).toEqual(['b']);
    expect(collidingLabels(stacked.map((b, i) => ({ ...b, x: 100 + i * 80 }))).size).toBe(0);
  });

  it('turns a label cut by the map edge into a dot', () => {
    const edge = [{ id: 'a', x: 20, y: 100, w: 60, h: 26, priority: 3 }];
    expect([...collidingLabels(edge, 14, 2, { w: 400, h: 300 })]).toEqual(['a']);
    expect(collidingLabels(edge).size).toBe(0);
  });
});
