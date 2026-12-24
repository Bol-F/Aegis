import type { ReactNode } from 'react';
import { Mark } from '../../components/Mark.tsx';

/** What Aegis is, as a drawing, beside what a person has to do now. */
export function SignInFrame({ children }: { children: ReactNode }) {
  return (
    <main className="sign-in" id="main">
      <div className="poster">
        <Calls />
        <p className="poster-name">
          <Mark />
          Aegis
        </p>
        <p className="poster-text">
          Decides on every tool call of your agents before it reaches its target.
        </p>
      </div>
      <div className="sign-in-side">
        <div className="sign-in-panel">{children}</div>
      </div>
    </main>
  );
}

/** Five calls at the wall: two pass, one of them with an unknown effect. */
function Calls() {
  return (
    <svg
      className="poster-calls"
      viewBox="0 0 800 780"
      preserveAspectRatio="xMaxYMid slice"
      aria-hidden="true"
      focusable="false"
    >
      <path className="poster-far" data-form="ended" d="M-2000 200H372M372 176v48" />
      <path data-form="passed" d="M-2000 300H800" />
      <path data-form="ended" d="M-2000 400H300M300 376v48" />
      <path data-form="held" d="M-2000 500H560M572 476v48M592 476v48" />
      <path data-form="passed" d="M-2000 600H627" />
      <path data-form="unknown" d="M640 600H800" />
      <path data-form="wall" d="M640-60V262M640 338V562M640 638V840" />
    </svg>
  );
}
