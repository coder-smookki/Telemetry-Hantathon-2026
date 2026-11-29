import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { HelpScreen } from './Help';
import { HELP_SECTIONS } from './helpContent';

describe('help screen', () => {
  const html = renderToStaticMarkup(createElement(HelpScreen));

  it('renders all 16 sections', () => {
    expect(HELP_SECTIONS).toHaveLength(16);
    for (const s of HELP_SECTIONS) {
      expect(html).toContain(`id="help-${s.id}"`);
    }
  });

  it('points every table-of-contents link to an existing anchor', () => {
    const hrefs = [...html.matchAll(/href="#([^"]+)"/g)].map((m) => m[1]);
    expect(hrefs).toHaveLength(HELP_SECTIONS.length);
    for (const h of hrefs) {
      expect(html).toContain(`id="${h}"`);
    }
  });

  it('uses plain hyphens only', () => {
    expect(JSON.stringify(HELP_SECTIONS)).not.toMatch(/[\u2013\u2014\u2192]/);
  });
});
