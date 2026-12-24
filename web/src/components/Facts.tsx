import type { ReactNode } from 'react';

interface FactsProps {
  children: ReactNode;
  columns?: 1 | 2;
  /** For long labels with short values, so that the values still stand in one column. */
  wide?: boolean;
}

export function Facts({ children, columns = 1, wide = false }: FactsProps) {
  return (
    <dl className="facts" data-columns={columns} data-wide={wide}>
      {children}
    </dl>
  );
}

export function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="fact">
      <dt>{label}</dt>
      <dd>{children}</dd>
    </div>
  );
}
