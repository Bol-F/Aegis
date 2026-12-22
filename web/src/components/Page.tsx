import { useEffect, type ReactNode, type Ref } from 'react';

interface PageProps {
  /** Text of the browser tab. Never contains evidence beyond a short ID. */
  documentTitle: string;
  section: string;
  heading: ReactNode;
  back?: ReactNode;
  actions?: ReactNode;
  lead?: ReactNode;
  children: ReactNode;
}

export function Page({
  documentTitle,
  section,
  heading,
  back,
  actions,
  lead,
  children,
}: PageProps) {
  useEffect(() => {
    document.title = `${documentTitle} · Aegis`;
  }, [documentTitle]);

  return (
    <>
      <div className="page-head">
        <div className="page-path">{back ?? <span>{section}</span>}</div>
        <h1 tabIndex={-1}>{heading}</h1>
        {lead ? <div className="page-lead">{lead}</div> : null}
        {actions ? <div className="page-actions">{actions}</div> : null}
      </div>
      {children}
    </>
  );
}

export function Section({
  title,
  headingRef,
  actions,
  children,
}: {
  title: string;
  /** Lets focus move to the title when a control beside it disappears. */
  headingRef?: Ref<HTMLHeadingElement>;
  actions?: ReactNode;
  children: ReactNode;
}) {
  return (
    <section className="section">
      <div className="section-head">
        <h2 ref={headingRef} tabIndex={headingRef ? -1 : undefined}>
          {title}
        </h2>
        {actions}
      </div>
      {children}
    </section>
  );
}
