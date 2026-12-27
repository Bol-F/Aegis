import { expect, it } from 'vitest';
import type { Integration } from '../../api/types.ts';
import { exampleRequest } from './RequestExample.tsx';

const integration = (id: string, dispatch: boolean, tool = 'incident.get') =>
  ({ id, dispatch_enabled: dispatch, tools: [{ name: tool }] }) as Integration;

it('names an integration that this installation has', () => {
  const list = [integration('archive', false), integration('tickets', true)];
  expect(exampleRequest(list)).toContain('"integration_id": "tickets"');
  expect(exampleRequest(list.slice(0, 1))).toContain('"integration_id": "archive"');
  expect(exampleRequest([integration('other', true, 'something')])).toContain('INTEGRATION_ID');
});

it('reads an issue if no integration has incidents', () => {
  const hub = integration('hub', true, 'issue.get');
  expect(exampleRequest([hub])).toContain('"integration_id": "hub"');
  expect(exampleRequest([hub])).toContain('"arguments": { "issue": "acme/app#12" }');
  expect(exampleRequest([integration('tickets', false), hub])).toContain('"tool": "issue.get"');
  expect(exampleRequest([hub, integration('tickets', true)])).toContain('"tool": "incident.get"');
});

it('leaves the token out', () => {
  expect(exampleRequest([])).toContain('Bearer $AEGIS_TOKEN');
});

it('holds a body that a server can read', () => {
  const body = /-d '([^']*)'$/.exec(exampleRequest([integration('tickets', true)]))?.[1];
  expect(JSON.parse(body ?? '')).toEqual({
    integration_id: 'tickets',
    tool: 'incident.get',
    arguments: { incident_id: 'INC-1042' },
  });
});
