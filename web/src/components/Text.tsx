import { shortId } from '../labels.ts';
import { visible } from './visible.ts';

/** Shows any value from the server as text, isolated from its surroundings. */
export function Text({ children }: { children: string }) {
  return <bdi className="untrusted">{visible(children)}</bdi>;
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
