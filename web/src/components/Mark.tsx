/** The letter A. Its crossbar goes through one leg, as a call goes through Aegis. */
export function Mark() {
  return (
    <svg className="mark" viewBox="0 0 40 40" aria-hidden="true" focusable="false">
      <path className="mark-leg" d="M6 35 18 6.5q2-4 4 0l3.2 7.7M29.6 24.6 34 35" />
      <path className="mark-bar" d="M15 25.5 35.5 17" />
    </svg>
  );
}
