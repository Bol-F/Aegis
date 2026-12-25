import { shortId } from '../labels.ts';
import { visible } from './visible.ts';

/** Up to here a name fits into every column, so it does not break at a hyphen. */
const SHORT = 14;

/** Shows any value from the server as text, isolated from its surroundings. */
export function Text({ children }: { children: string }) {
  const text = visible(children);
  return (
    <bdi className="untrusted" data-short={text.length <= SHORT || undefined}>
      {text}
    </bdi>
  );
}

/** A code, slug or revision that people compare character by character. */
export function Code({ children }: { children: string }) {
  return <bdi className="code">{visible(children)}</bdi>;
}

/** An ID shortened for display. The full value is on the detail screen. */
export function ShortId({ id }: { id: string }) {
  return (
    <bdi className="code short-id" title={visible(id)}>
      {visible(shortId(id))}
    </bdi>
  );
}
