import { readdir, readFile } from 'node:fs/promises';
import { describe, expect, it } from 'vitest';

const DONE = /var\(\s*--done\b/;

/** A color, a type size in rem or a radius that a token does not name. */
const RAW =
  /#[\da-f]{3,8}\b|\b(?:rgba?|hsla?|oklch|oklab|lab|lch|color-mix)\(|font-size: *[\d.]+(?:rem|px)|radius: *[\d.]+(?:rem|px|%)/gi;

const folder = new URL('../src/styles/', import.meta.url);

describe('color', () => {
  it('keeps the color of a confirmed effect for confirmed effects', async () => {
    const files = (await readdir(folder)).filter((name) => name.endsWith('.css'));
    const others: string[] = [];
    let uses = 0;
    for (const name of files) {
      const css = (await readFile(new URL(name, folder), 'utf8')).replace(/\/\*[^]*?\*\//g, '');
      for (const [, selector = '', body = ''] of css.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
        if (!DONE.test(body)) continue;
        uses += 1;
        const each = selector.split(',').map((part) => part.trim());
        others.push(...each.filter((part) => !part.includes("[data-form='done']")));
      }
    }
    expect(uses).toBeGreaterThan(0);
    expect(others).toEqual([]);
  });

  // The pages of screens.css still wait for their new design.
  it('takes every color, type size and radius of a new component from the tokens', async () => {
    const files = [
      'base.css',
      'components.css',
      'shell.css',
      'list.css',
      'call.css',
      'overview.css',
    ];
    const raw: string[] = [];
    for (const name of files) {
      const css = (await readFile(new URL(name, folder), 'utf8')).replace(/\/\*[^]*?\*\//g, '');
      for (const [line] of css.matchAll(RAW)) raw.push(`${name}: ${line}`);
    }
    expect(raw).toEqual([]);
  });
});
