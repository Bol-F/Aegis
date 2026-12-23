import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import '@fontsource-variable/atkinson-hyperlegible-next/wght.css';
import '@fontsource-variable/atkinson-hyperlegible-mono/wght.css';
import './styles/index.css';
import { App } from './App.tsx';
import { focusWhatIsClicked } from './components/focus.ts';
import { startRouter } from './router.tsx';
import { SessionProvider } from './session.tsx';

startRouter();
focusWhatIsClicked();

const root = document.getElementById('root');
if (!root) throw new Error('No root element');

createRoot(root).render(
  <StrictMode>
    <SessionProvider>
      <App />
    </SessionProvider>
  </StrictMode>,
);
