import { describe, expect, it } from 'vitest';
import { ticketLink } from './ticket.ts';

describe('ticketLink', () => {
  it('links web addresses only', () => {
    expect(ticketLink('https://tickets.example.test/1')).toBe('https://tickets.example.test/1');
    expect(ticketLink('http://127.0.0.1:9100/1')).toBe('http://127.0.0.1:9100/1');
    for (const url of ['javascript:alert(1)', 'data:text/html,x', '//host/x', 'INC-1', '', null]) {
      expect(ticketLink(url)).toBeNull();
    }
  });
});
