import { describe, expect, it } from 'vitest';
import { gateOf, widestGate } from './Gate.tsx';

describe('gate', () => {
  it('opens for an allow alone', () => {
    expect(gateOf('allow')).toBe('open');
    expect(gateOf('require_approval')).toBe('held');
    expect(gateOf('deny')).toBe('stopped');
  });

  it('stays shut for a decision that this page does not know', () => {
    expect(gateOf('allow_with_limits')).toBe('stopped');
    expect(gateOf('')).toBe('stopped');
    expect(gateOf('constructor')).toBe('stopped');
  });

  it('shows the widest of a few', () => {
    expect(widestGate(['stopped', 'held', 'open'])).toBe('open');
    expect(widestGate(['stopped', 'held'])).toBe('held');
    expect(widestGate(['stopped'])).toBe('stopped');
    expect(widestGate([])).toBe('stopped');
  });
});
