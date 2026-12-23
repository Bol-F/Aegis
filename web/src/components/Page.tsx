import { useEffect, type ReactNode, type Ref } from 'react';
import { useReviewCount, withCount } from '../reviewCount.ts';

interface PageProps {
  /** Text of the browser tab. Never contains evidence beyond a short ID. */
  documentTitle: string;
  heading: ReactNode;
  back?: ReactNode;
  actions?: ReactNode;
  lead?: ReactNode;
  children: ReactNode;
}

export function Page({ documentTitle, heading, back, actions, lead, children }: PageProps) {
  const count = useReviewCount();
  useEffect(() => {
    document.title = withCount(documentTitle, count);
  }, [documentTitle, count]);

  return (
    <>
      <div className="page-head">
        <div className="page-title">
          {back ? <div className="page-back">{back}</div> : null}
          <h1 tabIndex={-1}>{heading}</h1>
          {lead ? <div className="page-lead">{lead}</div> : null}
        </div>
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
