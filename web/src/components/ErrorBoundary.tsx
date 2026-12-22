import { Component, type ReactNode } from 'react';
import { LoadError } from './Notice.tsx';
import { Page } from './Page.tsx';

interface ErrorBoundaryProps {
  children: ReactNode;
}

/**
 * Replaces a page that cannot be drawn. The header around it stays, so the
 * person can go to another page or sign out. Give it a new key for each page.
 */
export class ErrorBoundary extends Component<ErrorBoundaryProps, { error: unknown }> {
  override state: { error: unknown } = { error: null };

  static getDerivedStateFromError(error: unknown) {
    return { error: error ?? new Error('Unknown') };
  }

  override render() {
    if (this.state.error === null) return this.props.children;
    return (
      <Page documentTitle="Page error" section="Aegis" heading="This page cannot be shown">
        <LoadError
          error={this.state.error}
          retryLabel="Reload the page"
          onRetry={() => {
            window.location.reload();
          }}
        />
      </Page>
    );
  }
}
