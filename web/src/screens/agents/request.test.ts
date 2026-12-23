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
