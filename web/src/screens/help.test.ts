import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { HelpScreen } from './Help';
import { HELP_LATENCY, HELP_ROLE_ROWS, HELP_ROLES, HELP_SECTIONS, HELP_TILES, splitFaq } from './helpContent';

describe('help screen', () => {
  const html = renderToStaticMarkup(createElement(HelpScreen));

  it('renders all 16 sections with a heading each', () => {
    expect(HELP_SECTIONS).toHaveLength(16);
    expect(new Set(HELP_SECTIONS.map((s) => s.id)).size).toBe(16);
    for (const s of HELP_SECTIONS) {
      expect(html).toContain(`id="help-${s.id}"`);
      expect(html).toContain(`id="help-${s.id}-title"`);
    }
  });

  it('points every table-of-contents and quick-start link to an existing anchor', () => {
    const hrefs = [...html.matchAll(/href="#([^"]+)"/g)].map((m) => m[1]);
    expect(hrefs).toHaveLength(HELP_SECTIONS.length + HELP_TILES.length);
    for (const h of hrefs) {
      expect(html).toContain(`id="${h}"`);
    }
  });

  it('gives every section a picture: a screenshot or a diagram', () => {
    for (const s of HELP_SECTIONS) {
      expect(Boolean(s.shot) || Boolean(s.diagram) || Boolean(s.chips), s.id).toBe(true);
    }
  });

  it('gives every image alt text, size and lazy loading', () => {
    const imgs = [...html.matchAll(/<img [^>]*>/g)].map((m) => m[0]);
    expect(imgs.length).toBe(HELP_SECTIONS.filter((s) => s.shot).length);
    for (const img of imgs) {
      expect(img).toMatch(/alt="[^"]{20,}"/);
      expect(img).toMatch(/width="\d+"/);
      expect(img).toMatch(/height="\d+"/);
      expect(img).toContain('loading="lazy"');
    }
  });

  it('matches every callout on a screenshot to a numbered step and hides it from screen readers', () => {
    for (const s of HELP_SECTIONS) {
      for (const m of s.shot?.marks ?? []) {
        expect(m.n, s.id).toBeGreaterThanOrEqual(1);
        expect(m.n, s.id).toBeLessThanOrEqual(s.steps?.length ?? 0);
        expect(m.x).toBeGreaterThanOrEqual(0);
        expect(m.x).toBeLessThanOrEqual(100);
        expect(m.y).toBeGreaterThanOrEqual(0);
        expect(m.y).toBeLessThanOrEqual(100);
      }
    }
    expect(html).not.toMatch(/class="help-shot__mark"(?![^>]*aria-hidden="true")/);
  });

  it('keeps the role matrix and latency legend complete', () => {
    expect(HELP_ROLES).toHaveLength(3);
    for (const r of HELP_ROLE_ROWS) {
      expect(r.allowed).toHaveLength(3);
    }
    expect(HELP_LATENCY.map((l) => l.tone)).toEqual(['ok', 'warn', 'bad', 'empty']);
  });

  it('splits FAQ entries into a question and an answer', () => {
    const faq = HELP_SECTIONS.find((s) => s.id === 'faq');
    for (const t of faq?.steps ?? []) {
      const { q, a } = splitFaq(t);
      expect(q.endsWith('?')).toBe(true);
      expect(a.length).toBeGreaterThan(0);
    }
  });

  it('uses plain hyphens only and the agreed wording', () => {
    const text = JSON.stringify([HELP_SECTIONS, HELP_TILES, HELP_ROLE_ROWS, HELP_LATENCY]);
    expect(text).not.toMatch(/[\u2013\u2014\u2192]/);
    expect(html).not.toMatch(/[\u2013\u2014\u2192]/);
    expect(text.toLowerCase()).not.toContain('демо');
    expect(text).not.toMatch(/ГЛОНАСС(?!\/GPS)/);
  });
});
