import type { ReactNode } from 'react';

/** The columns of every list of calls. */
export function CallTableHead({ time, seq = false }: { time: string; seq?: boolean }) {
  return (
    <thead role="rowgroup">
      <tr role="row">
        {seq ? (
          <Column name="cell-seq">
            <span>Seq</span>
          </Column>
        ) : null}
        <Column name="cell-time">
          {time}
          <span className="cell-utc">, UTC</span>
        </Column>
        <Column name="cell-agent">Agent</Column>
        <Column name="cell-ask">Asked to</Column>
        <Column name="cell-decision">Inside Aegis</Column>
        <Column name="cell-outcome">At the target</Column>
        <Column name="cell-id">
          <span>Call ID</span>
        </Column>
      </tr>
    </thead>
  );
}

function Column({ name, children }: { name: string; children: ReactNode }) {
  return (
    <th role="columnheader" scope="col" className={name}>
      {children}
    </th>
  );
}

const cells = ['cell-time', 'cell-agent', 'cell-action', 'cell-decision', 'cell-outcome'];

/**
 * The empty list, before its rows are there or if they never came. It is only
 * for the eye, because the page says in words what it waits for.
 */
export function CallTablePlaceholder({ time, rows }: { time: string; rows: number }) {
  return (
    <table className="grid feed placeholder" aria-hidden="true">
      <CallTableHead time={time} />
      <tbody>
        {Array.from({ length: rows }, (_, row) => (
          <tr key={row} data-kind="call">
            {cells.map((cell) => (
              <td key={cell} className={cell}>
                <span className="bar" />
              </td>
            ))}
            <td className="cell-id" />
          </tr>
        ))}
      </tbody>
    </table>
  );
}
