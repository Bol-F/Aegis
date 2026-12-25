import { describe, expect, it } from 'vitest';
import { visible } from './components/visible.ts';
import { connectionState } from './connection.ts';
import { eventText, outcomeLabel, reasonText, shortId } from './labels.ts';
import { age, countdown, fieldToUtc, gap, span, utcParts, utcToField } from './time.ts';

describe('time', () => {
  it('shows the digits the server sent', () => {
    expect(utcParts('2026-12-22T23:59:59.999999Z')).toEqual({
      date: '22 Dec 2026',
      time: '23:59:59',
      precise: '23:59:59.999',
      day: '2026-12-22',
    });
    expect(utcParts('2026-12-22T12:00:00+02:00')).toBeNull();
  });

  it('counts down to zero and stops', () => {
    expect(countdown(132_000)).toBe('02:12');
    expect(countdown(400)).toBe('00:01');
    expect(countdown(0)).toBe('00:00');
    expect(countdown(-5000)).toBe('00:00');
    expect(countdown(3_849_000)).toBe('1:04:09');
    expect([-1, 400, 60_000, 94_200, 720_000, 6_600_000, 7_200_000].map(span)).toEqual([
      '0 s',
      '1 s',
      '1 min',
      '1 min 35 s',
      '12 min',
      '1 h 50 min',
      '2 h',
    ]);
  });

  it('shortens ages and gaps', () => {
    expect([age(-1), age(4200), age(720_000), age(7_200_000), age(259_200_000)]).toEqual([
      '0 s',
      '4 s',
      '12 min',
      '2 h',
      '3 d',
    ]);
    expect(gap('2026-12-22T12:00:00.000000Z', '2026-12-22T12:00:00.214000Z')).toBe('+0.214 s');
  });

  it('reads a date field as UTC', () => {
    expect(fieldToUtc('2026-12-22T09:30')).toBe('2026-12-22T09:30:00Z');
    expect(fieldToUtc('')).toBeNull();
    expect(utcToField('2026-12-22T09:30:00Z')).toBe('2026-12-22T09:30');
  });
});

describe('connection', () => {
  const answered = { lastAnswerAt: 100_000, lost: false, fault: false, clockOffset: 0 };

  it('claims a connection only while the last answer is recent', () => {
    expect(connectionState(answered, 100_000)).toBe('connected');
    // The slowest poll with its timeout.
    expect(connectionState(answered, 115_000)).toBe('connected');
    expect(connectionState(answered, 120_000)).toBe('quiet');
    expect(connectionState(answered, 1_300_000)).toBe('quiet');
  });

  it('says that nothing answers, however short that is', () => {
    expect(connectionState({ ...answered, lost: true }, 100_000)).toBe('lost');
    expect(connectionState({ ...answered, lastAnswerAt: null }, 100_000)).toBe('quiet');
  });

  it('tells a fault of Aegis from a lost connection', () => {
    expect(connectionState({ ...answered, fault: true }, 100_000)).toBe('fault');
  });
});

describe('untrusted text', () => {
  it('makes control and direction characters visible', () => {
    expect(visible('ops\u202Etxt.exe')).toBe('ops\\u{202E}txt.exe');
    expect(visible('a\u0000b\nc')).toBe('a\\u{0000}b\\u{000A}c');
    expect(visible('zero\u200Bwidth')).toBe('zero\\u{200B}width');
    expect(visible('<b>Ünï</b>')).toBe('<b>Ünï</b>');
  });
});

describe('labels', () => {
  it('treats a state it does not know as unknown', () => {
    expect(outcomeLabel('brand_new', null)).toMatchObject({ form: 'unknown', final: false });
  });

  it('does not call a refused request malformed, and explains its code', () => {
    expect(eventText('request.rejected')).toBe('Request refused before a decision');
    expect(reasonText('agent_inactive')).toBe('The agent is disabled.');
    expect(reasonText('added_later')).toBeNull();
  });

  it('shortens long IDs only', () => {
    expect(shortId('0dc15ed8-9653-4c71-a221-42e895ae76c9')).toBe('0dc1…76c9');
    expect(shortId('p4')).toBe('p4');
  });
});
