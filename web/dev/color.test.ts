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

  it('takes every color, type size and radius from the tokens', async () => {
    const files = (await readdir(folder)).filter(
      (name) => name.endsWith('.css') && name !== 'tokens.css',
    );
    expect(files.length).toBeGreaterThan(8);
    const raw: string[] = [];
    for (const name of files) {
      const css = (await readFile(new URL(name, folder), 'utf8')).replace(/\/\*[^]*?\*\//g, '');
      for (const [line] of css.matchAll(RAW)) raw.push(`${name}: ${line}`);
    }
    expect(raw).toEqual([]);
  });

  it('uses no name that nothing defines', async () => {
    const files = (await readdir(folder)).filter((name) => name.endsWith('.css'));
    const all = await Promise.all(files.map((name) => readFile(new URL(name, folder), 'utf8')));
    const css = all.join('\n').replace(/\/\*[^]*?\*\//g, '');
    const defined = new Set([...css.matchAll(/(--[\w-]+)\s*:/g)].map(([, name]) => name));
    const used = [...css.matchAll(/var\(\s*(--[\w-]+)\s*\)/g)].map(([, name]) => name);
    expect(used.length).toBeGreaterThan(100);
    expect(used.filter((name) => !defined.has(name))).toEqual([]);
  });
});
