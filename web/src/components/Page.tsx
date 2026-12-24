import {
  createContext,
  use,
  useEffect,
  type ComponentProps,
  type ReactNode,
  type Ref,
} from 'react';
import { useReviewCount, withCount } from '../reviewCount.ts';

/**
 * A call can open beside its list. Then the list stays the page, and the call is
 * one level below it, but the browser tab names the call.
 */
type PagePlace = 'whole' | 'list' | 'beside';
export const PagePlaceContext = createContext<PagePlace>('whole');

/** Inside a page that has nothing else to show, so that its one button is the main one. */
export const PageStateContext = createContext(false);

interface PageProps {
  /** Text of the browser tab. Never contains evidence beyond a short ID. */
  documentTitle: string;
  heading: ReactNode;
  /** How much is on the page, or that it is loading. */
  note?: ReactNode;
  back?: ReactNode;
  actions?: ReactNode;
  lead?: ReactNode;
  children: ReactNode;
}

export function Page({ documentTitle, heading, note, back, actions, lead, children }: PageProps) {
  const count = useReviewCount();
  const place = use(PagePlaceContext);
  useEffect(() => {
    if (place !== 'list') document.title = withCount(documentTitle, count);
  }, [documentTitle, count, place]);

  return (
    <>
      {/* A title with evidence in it can be long, and one with buttons is high. The others stay. */}
      <div
        className="page-head"
        data-fixed={typeof heading === 'string' && !actions && place !== 'beside'}
      >
        <div className="page-title">
          {back && place !== 'beside' ? <div className="page-back">{back}</div> : null}
          <Heading depth={1} className="page-heading" tabIndex={-1}>
            {heading}
          </Heading>
          {note ? <div className="page-note">{note}</div> : null}
        </div>
        {actions ? <div className="page-actions">{actions}</div> : null}
      </div>
      {lead ? <div className="page-lead">{lead}</div> : null}
      {children}
    </>
  );
}

/**
 * Everything below the title, while a page loads, when it is empty and when it
 * cannot be read. It has the two sides already, so the frame stays the same.
 */
export function PageState({ children }: { children: ReactNode }) {
  return (
    <PageStateContext value={true}>
      <div className="page-state">{children}</div>
    </PageStateContext>
  );
}

/** The title of a page, of a part of it, or of a part of that. */
export function Heading({ depth, ...rest }: { depth: 1 | 2 | 3 } & ComponentProps<'h1'>) {
  const level = depth + (use(PagePlaceContext) === 'beside' ? 1 : 0);
  const Tag = `h${String(level)}` as 'h1' | 'h2' | 'h3' | 'h4';
  return <Tag data-depth={depth} {...rest} />;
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
        <Heading depth={2} ref={headingRef} tabIndex={headingRef ? -1 : undefined}>
          {title}
        </Heading>
        {actions}
      </div>
      {children}
    </section>
  );
}
