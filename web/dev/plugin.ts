import type { Plugin } from 'vite';
import { createMock } from './server.ts';

/** Answers the management API inside `pnpm dev`. A build never loads it. */
export function mockManagementApi(): Plugin {
  return {
    name: 'aegis-mock-management-api',
    apply: 'serve',
    configureServer(server) {
      const handle = createMock({ live: true });
      server.middlewares.use((req, res, next) => {
        handle(req, res).then((handled) => {
          if (!handled) next();
        }, next);
      });
    },
  };
}
