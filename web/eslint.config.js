import js from '@eslint/js';
import globals from 'globals';
import reactHooks from 'eslint-plugin-react-hooks';
import { readdirSync } from 'node:fs';
import tseslint from 'typescript-eslint';

const screens = readdirSync(new URL('src/screens', import.meta.url));

const browserStores = ['localStorage', 'sessionStorage', 'indexedDB'];
const requests = ['fetch', 'XMLHttpRequest', 'WebSocket', 'EventSource'];

/** Forbids the network and browser storage, except for the names in `allowed`. */
function restricted(allowed = []) {
  const stores = browserStores.filter((name) => !allowed.includes(name));
  return {
    'no-restricted-globals': [
      'error',
      ...requests.map((name) => ({ name, message: 'Only src/api talks to the server.' })),
      ...stores.map((name) => ({ name, message: 'Evidence must not outlive the session.' })),
    ],
    'no-restricted-properties': [
      'error',
      ...['window', 'globalThis', 'self'].flatMap((object) =>
        [...requests, ...stores].map((property) => ({
          object,
          property,
          message: 'See no-restricted-globals.',
        })),
      ),
      {
        object: 'navigator',
        property: 'sendBeacon',
        message: 'Only src/api talks to the server.',
      },
    ],
  };
}

export default tseslint.config(
  { ignores: ['node_modules', 'test-results', 'playwright-report'] },
  { linterOptions: { reportUnusedDisableDirectives: 'error' } },
  js.configs.recommended,
  {
    files: ['**/*.{ts,tsx}'],
    extends: [tseslint.configs.strictTypeChecked, tseslint.configs.stylisticTypeChecked],
    languageOptions: {
      parserOptions: {
        project: ['./tsconfig.json', './tsconfig.node.json'],
        tsconfigRootDir: import.meta.dirname,
      },
    },
    rules: {
      eqeqeq: 'error',
      '@typescript-eslint/no-unused-vars': [
        'error',
        { argsIgnorePattern: '^_', varsIgnorePattern: '^_' },
      ],
      '@typescript-eslint/consistent-type-imports': 'error',
      '@typescript-eslint/switch-exhaustiveness-check': [
        'error',
        { considerDefaultExhaustiveForUnions: true },
      ],
    },
  },
  {
    files: ['src/**/*.{ts,tsx}'],
    extends: [reactHooks.configs.flat.recommended],
    languageOptions: { globals: globals.browser },
    rules: {
      ...restricted(),
      'no-restricted-syntax': [
        'error',
        {
          selector: "JSXAttribute[name.name='dangerouslySetInnerHTML']",
          message: 'Labels come from agents. Render them as text.',
        },
        {
          selector: "JSXAttribute[name.name='style']",
          message: 'The page policy blocks inline styles. Use a class.',
        },
        {
          selector: 'MemberExpression[property.name=/^(innerHTML|outerHTML|insertAdjacentHTML)$/]',
          message: 'Labels come from agents. Render them as text.',
        },
      ],
      'no-restricted-imports': [
        'error',
        { patterns: [{ group: ['**/dev/**'], message: 'The mock is not part of the product.' }] },
      ],
    },
  },
  {
    files: ['src/api/client.ts'],
    rules: { 'no-restricted-globals': 'off', 'no-restricted-properties': 'off' },
  },
  // It keeps one address of this app while the person signs in at the provider.
  { files: ['src/returnPath.ts'], rules: restricted(['sessionStorage']) },
  // A screen may use shared code, but never the insides of another screen.
  ...screens.map((screen) => ({
    files: [`src/screens/${screen}/**/*.{ts,tsx}`],
    rules: {
      'no-restricted-imports': [
        'error',
        {
          patterns: [
            { group: ['**/dev/**'], message: 'The mock is not part of the product.' },
            {
              group: screens.filter((other) => other !== screen).map((other) => `../${other}/**`),
              message: 'A screen must not import the insides of another screen.',
            },
          ],
        },
      ],
    },
  })),
  {
    files: ['eslint.config.js', 'dev/**/*.ts', 'e2e/**/*.ts', '*.ts'],
    languageOptions: { globals: globals.node },
  },
);
