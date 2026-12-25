import { describe, expect, it } from 'vitest';
import { exampleInWords, ruleIdsIn, syntaxProblem } from './text.ts';

describe('a policy as text', () => {
  it('is sent only if it is one JSON object', () => {
    expect(syntaxProblem('{"schema": "policy/v2"}')).toBeNull();
    // The server refuses a name that occurs twice. Reading it here would hide that.
    expect(syntaxProblem('{"a": 1, "a": 2}')).toBeNull();
    expect(syntaxProblem('[]')).toBe('The document must be one JSON object.');
    expect(syntaxProblem('null')).toBe('The document must be one JSON object.');
    expect(syntaxProblem('{"a": 1},"b": {}')).toMatch(/^This is not valid JSON\./);
    expect(syntaxProblem('{\n  "a": x\n}')).toMatch(/^This is not valid JSON\./);
    expect(syntaxProblem('')).toMatch(/^This is not valid JSON\./);
  });

  it('says where the mistake is, for the mistakes that people make', () => {
    const rules = '{\n  "id": "lab-default",\n  "rules": [\n    { "id": "a" }';
    const place = (text: string) => syntaxProblem(text)?.replace('This is not valid JSON. ', '');
    expect(place(`${rules},\n  ]\n}`)).toBe('Look at line 5, column 3.');
    expect(place(`${rules}\n  ],\n}`)).toBe('Look at line 6, column 1.');
    expect(place(`${rules}\n    { "id": "b" }\n  ]\n}`)).toBe('Look at line 5, column 5.');
    expect(place(`${rules}\n  ],\n  "more": yes\n}`)).toBe('Look at line 6, column 11.');
    expect(place(rules.slice(0, -5))).toMatch(/line 4|too early/);
    expect(place(`${rules}\n  ]\n`)).toMatch(/line 6|too early/);
  });

  it('gives the rule IDs in order, also from a document with faults', () => {
    expect(ruleIdsIn('{"rules": [{"id": "a"}, {"id": 5}, null, {"id": "b"}]}')).toEqual([
      ...['a', '', '', 'b'],
    ]);
    for (const text of ['{', '{}', 'null', '{"rules": 5}']) expect(ruleIdsIn(text)).toEqual([]);
  });
});

describe('an example of a change', () => {
  const example = { arguments: {}, alike: {}, other: [], absent: [], calls: {} };

  it('names only what makes the difference', () => {
    expect(exampleInWords(example)).toBeNull();
    expect(exampleInWords({ ...example, arguments: { incident_id: 'INC-1' } })).toBe(
      'For example with incident_id INC-1',
    );
    expect(
      exampleInWords({
        arguments: { level: 3, urgent: false },
        alike: {},
        other: ['incident_id'],
        absent: ['note'],
        calls: { hour: 20, minute: 1 },
      }),
    ).toBe(
      'For example with level 3, urgent false, any other incident_id, no note, ' +
        'after 20 calls within one hour and 1 call within one minute',
    );
  });

  it('says that a difference ends when a limit is reached', () => {
    expect(exampleInWords({ ...example, calls: { hour: 0 } })).toBe(
      'Until the limit for one hour is reached',
    );
    expect(exampleInWords({ ...example, calls: { hour: 20, minute: 0 } })).toBe(
      'After 20 calls within one hour, until the limit for one minute is reached',
    );
  });

  it('counts the other values that the rules name', () => {
    const several = { ...example, arguments: { constructor: 'INC-1', level: 3 } };
    expect(exampleInWords(several)).toBe('For example with constructor INC-1, level 3');
    expect(exampleInWords({ ...several, alike: { constructor: 1 } })).toBe(
      'For example with constructor INC-1 or 1 other value that the rules name, level 3',
    );
    expect(exampleInWords({ ...several, alike: { constructor: 4 } })).toBe(
      'For example with constructor INC-1 or 4 other values that the rules name, level 3',
    );
  });

  it('counts all other numbers, and shows both truth values', () => {
    const several = { ...example, arguments: { version: 6, urgent: false } };
    expect(exampleInWords({ ...several, alike: { version: 2_147_483_641 } })).toBe(
      'For example with version 6 or 2,147,483,641 other numbers, urgent false',
    );
    expect(exampleInWords({ ...several, alike: { version: 1, urgent: 1 } })).toBe(
      'For example with version 6 or 1 other number, urgent true or false',
    );
  });
});
