// Compares an answer with contracts/rest/management.v1.yaml. It knows only the
// keywords that this document uses and refuses any other, so a new rule of the
// contract cannot go unchecked. Only the unit tests load it.
import { readFileSync } from 'node:fs';
import { parse } from 'yaml';

type Json = Record<string, unknown>;

const ignored = new Set(['description', 'examples', 'default']);
const formats: Record<string, RegExp> = {
  uuid: /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/,
  'date-time': /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$/,
};
// The rules for every endpoint are text in the document.
const LOOKS_LIKE_TIME = /^\d{4}-\d\d-\d\dT/;
const TIME = /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{6}Z$/;

function isObject(value: unknown): value is Json {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function typeOf(value: unknown): string {
  if (value === null) return 'null';
  if (Array.isArray(value)) return 'array';
  if (typeof value === 'number') return Number.isInteger(value) ? 'integer' : 'number';
  return typeof value;
}

export interface Operation {
  method: string;
  path: string;
  pattern: RegExp;
  definition: Json;
}

export interface Exchange {
  method: string;
  /** With its query. */
  path: string;
  sent?: unknown;
  status: number;
  body: unknown;
}

export class Contract {
  readonly operations: Operation[];
  readonly #document: Json;
  /** Every field that an answer had so far, such as Approval.state. */
  readonly seen = new Set<string>();

  constructor(document: unknown) {
    if (!isObject(document)) throw new Error('Not a contract');
    this.#document = document;
    this.operations = Object.entries(document['paths'] as Record<string, Json>)
      .flatMap(([path, item]) =>
        Object.entries(item).map(([method, definition]) => ({
          method: method.toUpperCase(),
          path,
          pattern: new RegExp(`^${path.replace(/\{[^}]+\}/g, '[^/]+')}$`),
          definition: definition as Json,
        })),
      )
      // /policies/active comes before /policies/{revision}.
      .sort((a, b) => a.path.split('{').length - b.path.split('{').length);
  }

  static read(name: string): Contract {
    const file = new URL(`../../contracts/rest/${name}`, import.meta.url);
    return new Contract(parse(readFileSync(file, 'utf8')));
  }

  operation(method: string, path: string): Operation | undefined {
    const [pathname = ''] = path.split('?');
    return this.operations.find((each) => each.method === method && each.pattern.test(pathname));
  }

  /** Says what is wrong with one answer, and with a request that was accepted. */
  problems({ method, path, sent, status, body }: Exchange): string[] {
    const found: string[] = [];
    const operation = this.operation(method, path);
    if (!operation) {
      if (status < 400) return [`${method} ${path} is not in the contract`];
      this.#check({ $ref: '#/components/schemas/Error' }, body, 'body', '', found);
      return found;
    }
    const { definition } = operation;
    const responses = definition['responses'] as Record<string, Json>;
    const answer = responses[String(status)];
    if (!answer) return [`${method} ${operation.path} may not answer ${String(status)}`];
    const content = this.#resolve(answer)['content'] as Json | undefined;
    const media = content?.['application/json'] as Json | undefined;
    const place = `${method} ${operation.path}`;
    if (media) this.#check(media['schema'], body, 'body', place, found);
    else if (body !== null) found.push('body: none is declared');

    if (status < 400) {
      this.#checkQuery((definition['parameters'] ?? []) as Json[], path, found);
      const request = definition['requestBody'] as Json | undefined;
      const accepted = (request?.['content'] as Record<string, Json> | undefined)?.[
        'application/json'
      ];
      if (accepted) this.#check(accepted['schema'], sent, 'request', '', found, true);
      else if (sent !== undefined) found.push('request: no body is declared');
    }
    return found.map((problem) => `${method} ${path} with ${String(status)}: ${problem}`);
  }

  #checkQuery(parameters: Json[], path: string, found: string[]): void {
    const query = new URLSearchParams(path.split('?')[1]);
    for (const name of new Set(query.keys())) {
      if (!parameters.some((each) => each['in'] === 'query' && each['name'] === name)) {
        found.push(`query: ${name} is not declared`);
      }
    }
    for (const { name, in: place, required, schema } of parameters) {
      if (place !== 'query') continue;
      const values = query.getAll(String(name));
      if (values.length === 0 && required === true) found.push(`query: ${String(name)} is missing`);
      if (values.length > 1) found.push(`query: ${String(name)} is repeated`);
      const integer = isObject(schema) && this.#resolve(schema)['type'] === 'integer';
      for (const value of values) {
        const typed = integer && /^-?\d+$/.test(value) ? Number(value) : value;
        this.#check(schema, typed, `query ${String(name)}`, '', found, true);
      }
    }
  }

  /** Every field that the successful answers can have. */
  fields(operation: Operation): Set<string> {
    const names = new Set<string>();
    const visit = (schema: unknown, at: string) => {
      const { owner, properties, additional, items, choices } = this.#shape(schema, at);
      for (const choice of choices) visit(choice, owner);
      for (const [name, field] of Object.entries(properties)) {
        const key = `${field.owner}.${name}`;
        // A schema can contain itself.
        if (names.has(key)) continue;
        names.add(key);
        visit(field.schema, key);
      }
      if (isObject(additional)) visit(additional, `${at}{}`);
      if (items !== undefined) visit(items, `${at}[]`);
    };
    const responses = operation.definition['responses'] as Record<string, Json>;
    for (const [status, answer] of Object.entries(responses)) {
      const content = this.#resolve(answer)['content'] as Json | undefined;
      const media = content?.['application/json'] as Json | undefined;
      if (status < '300' && media) visit(media['schema'], `${operation.method} ${operation.path}`);
    }
    return names;
  }

  #resolve(value: Json): Json {
    const ref = value['$ref'];
    if (typeof ref !== 'string') return value;
    const beside = Object.keys(value).find((name) => name !== '$ref' && !ignored.has(name));
    if (beside !== undefined) throw new Error(`The contract uses ${beside} beside ${ref}`);
    let target: unknown = this.#document;
    for (const part of ref.replace(/^#\//, '').split('/')) {
      target = isObject(target) ? target[part] : undefined;
    }
    if (!isObject(target)) throw new Error(`Nothing at ${ref}`);
    return this.#resolve(target);
  }

  #name(schema: unknown, otherwise: string): string {
    const ref = isObject(schema) ? schema['$ref'] : undefined;
    return typeof ref === 'string' ? (ref.split('/').at(-1) ?? otherwise) : otherwise;
  }

  /** Joins the members of allOf into one description. Every rule of each applies. */
  #shape(schema: unknown, at: string) {
    if (!isObject(schema)) throw new Error(`No schema at ${at}`);
    const owner = this.#name(schema, at);
    const own = this.#resolve(schema);
    const shape = {
      owner,
      rules: Object.entries(own),
      properties: {} as Record<string, { schema: unknown; owner: string }>,
      required: [...((own['required'] ?? []) as string[])],
      additional: own['additionalProperties'],
      items: own['items'],
      choices: (own['oneOf'] ?? []) as unknown[],
    };
    for (const member of (own['allOf'] ?? []) as unknown[]) {
      const part = this.#shape(member, owner);
      Object.assign(shape.properties, part.properties);
      shape.required.push(...part.required);
      shape.rules.push(...part.rules);
    }
    for (const [name, field] of Object.entries((own['properties'] ?? {}) as Json)) {
      shape.properties[name] = { schema: field, owner };
    }
    return shape;
  }

  /** `at` is the place in the answer, and `key` the place in the contract. */
  #check(
    schema: unknown,
    value: unknown,
    at: string,
    key: string,
    found: string[],
    request = false,
  ): void {
    const shape = this.#shape(schema, key);
    const { rules, properties, required, additional, items } = shape;
    const wrong = (text: string) => {
      found.push(`${at}: ${text}`);
    };
    for (const [keyword, rule] of rules) {
      if (ignored.has(keyword)) continue;
      switch (keyword) {
        case 'type': {
          const types = [rule].flat();
          const type = typeOf(value);
          if (!types.includes(type) && !(type === 'integer' && types.includes('number'))) {
            wrong(`${type} instead of ${types.join(' or ')}`);
          }
          break;
        }
        case 'enum':
          if (!(rule as unknown[]).includes(value)) wrong(`${JSON.stringify(value)} is no value`);
          break;
        case 'const':
          if (value !== rule) wrong(`${JSON.stringify(value)} instead of ${String(rule)}`);
          break;
        case 'pattern':
          if (typeof value === 'string' && !new RegExp(String(rule), 'u').test(value)) {
            wrong(`${JSON.stringify(value)} does not match ${String(rule)}`);
          }
          break;
        case 'format': {
          const format = formats[String(rule)];
          if (!format) throw new Error(`Unknown format ${String(rule)}`);
          if (typeof value === 'string' && !format.test(value)) wrong(`no ${String(rule)}`);
          break;
        }
        case 'minimum':
          if (typeof value === 'number' && value < Number(rule)) wrong('too small');
          break;
        case 'maximum':
          if (typeof value === 'number' && value > Number(rule)) wrong('too large');
          break;
        case 'maxItems':
          if (Array.isArray(value) && value.length > Number(rule)) wrong('too many items');
          break;
        case 'minItems':
          if (Array.isArray(value) && value.length < Number(rule)) wrong('too few items');
          break;
        case 'minProperties':
          if (isObject(value) && Object.keys(value).length < Number(rule)) wrong('too few fields');
          break;
        case 'maxProperties':
          if (isObject(value) && Object.keys(value).length > Number(rule)) wrong('too many fields');
          break;
        case 'uniqueItems':
          if (Array.isArray(value) && new Set(value.map(String)).size < value.length) {
            wrong('an item twice');
          }
          break;
        case 'propertyNames':
          for (const name of Object.keys(isObject(value) ? value : {})) {
            this.#check(rule, name, `${at} name ${name}`, key, found, request);
          }
          break;
        case 'oneOf': {
          const answers = shape.choices.map((choice) => {
            const own: string[] = [];
            this.#check(choice, value, at, shape.owner, own, request);
            return own;
          });
          const fitting = answers.filter((each) => each.length === 0).length;
          if (fitting !== 1) wrong(`fits ${String(fitting)} choices: ${answers.flat().join(', ')}`);
          break;
        }
        // #shape reads these. The code below compares them.
        case 'properties':
        case 'required':
        case 'additionalProperties':
        case 'allOf':
        case 'items':
          break;
        default:
          throw new Error(`The contract uses the unknown keyword ${keyword} at ${at}`);
      }
    }
    if (typeof value === 'string' && LOOKS_LIKE_TIME.test(value) && !request && !TIME.test(value)) {
      wrong(`the time ${value} has no microseconds`);
    }
    if (Array.isArray(value) && items !== undefined) {
      value.forEach((item, index) => {
        this.#check(items, item, `${at}[${String(index)}]`, `${key}[]`, found, request);
      });
    }
    if (!isObject(value)) return;
    const described = Object.keys(properties).length > 0 || additional !== undefined;
    // Absent values are null and never missing. A request may leave out a field, and so may
    // a document that a person wrote, which has no other fields than the known ones.
    const written = request || !described || additional === false;
    const expected = written ? required : Object.keys(properties);
    for (const name of expected) if (!(name in value)) wrong(`${name} is missing`);
    if (!described) return;
    for (const [name, field] of Object.entries(value)) {
      const known = properties[name];
      if (known) {
        const place = `${known.owner}.${name}`;
        if (!request) this.seen.add(place);
        this.#check(known.schema, field, `${at}.${name}`, place, found, request);
      } else if (isObject(additional)) {
        this.#check(additional, field, `${at}.${name}`, `${key}{}`, found, request);
      } else if (additional !== true) wrong(`${name} is not in the contract`);
    }
  }
}
