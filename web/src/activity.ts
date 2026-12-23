// Tells what a person does from what a timer does. The server ends a session
// that nobody uses, so a request that only a timer caused has to say so.

/** A page that polls asks more often than this. */
const POLL_GAP_MS = 15_000;
/** How often every page asks who is signed in, and with which roles. */
export const CHECK_MS = 60_000;
/** What the page needs this soon after input is there because of the person. */
const FOLLOWS_MS = 10_000;

/** Remembers whether a person used this page since the server last heard of it. */
export class Activity {
  #used = false;
  #usedAt = 0;
  #countedAt = 0;
  #polledAt = 0;

  /** A person moved the pointer, scrolled or pressed a key. */
  use(): void {
    this.#used = true;
    this.#usedAt = Date.now();
  }

  /** True shortly after a person did something. */
  get recent(): boolean {
    return Date.now() - this.#usedAt < FOLLOWS_MS;
  }

  /** A timer asked for something that is on the page. */
  poll(): void {
    this.#polledAt = Date.now();
  }

  /** Decides whether the server should count a request as use of the session. */
  count(background: boolean): boolean {
    if (background && !this.#used) return false;
    this.#used = false;
    this.#countedAt = Date.now();
    return true;
  }

  /** True while no poll would notice that the session ended. */
  get quiet(): boolean {
    return Date.now() - this.#polledAt > POLL_GAP_MS;
  }

  /** True if the server should hear of a person now, because no poll will tell it. */
  get due(): boolean {
    return this.#used && this.quiet && Date.now() - this.#countedAt >= CHECK_MS;
  }
}

const inputs = ['pointerdown', 'pointermove', 'wheel', 'keydown'] as const;
const passive = { capture: true, passive: true };

/** Calls back for real input, until the returned function is called. */
export function watchInput(onInput: () => void): () => void {
  let place: string | null = null;
  const listen = (event: PointerEvent | WheelEvent | KeyboardEvent) => {
    if (!event.isTrusted) return;
    if (event.type === 'pointermove' && 'screenX' in event) {
      // Rows that move under a resting pointer are not a person.
      const next = `${String(event.screenX)}/${String(event.screenY)}`;
      const moved = place !== null && place !== next;
      place = next;
      if (!moved) return;
    }
    onInput();
  };
  for (const name of inputs) window.addEventListener(name, listen, passive);
  return () => {
    for (const name of inputs) window.removeEventListener(name, listen, passive);
  };
}
