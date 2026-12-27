// Serves contracts/rest/management.v1.yaml from memory. Each sign-in gets its
// own world, so browser tests can run side by side without sharing state.
import { randomUUID } from 'node:crypto';
import type { IncomingMessage, ServerResponse } from 'node:http';
import type { AgentStatus, EventRow, Health, PolicyDocument, Vote } from '../src/api/types.ts';
import { NAME, repeatsName } from './check.ts';
import {
  eventRow,
  idOf,
  iso,
  personas,
  World,
  type StoredApproval,
  type StoredEvent,
} from './world.ts';

const COOKIE = 'aegis_mock_session';

export interface MockOptions {
  /** Adds a call now and then, so that the feed moves while someone watches. */
  live: boolean;
}

class Refusal extends Error {
  readonly status: number;
  readonly body: Record<string, unknown>;

  constructor(status: number, reason: string, more: Record<string, unknown> = {}) {
    super(reason);
    this.status = status;
    this.body = { reason, ...more };
  }
}

type Reply = [status: number, body?: unknown];
type Json = Record<string, unknown>;

const RECEIPT = /^[A-Za-z0-9][A-Za-z0-9._:-]{2,127}$/;
/** The only pairs of vote and reason that the real server accepts. */
const REASONS: Record<Vote, string[]> = {
  approve: ['verified_with_requester', 'matches_ticket'],
  reject: ['wrong_target', 'not_needed', 'insufficient_context', 'suspicious_request'],
};

export function createMock(options: MockOptions) {
  const sessions = new Map<string, World>();
  let lastAddition = Date.now();

  /** Returns false when the path belongs to the page and not to the API. */
  return async function handle(req: IncomingMessage, res: ServerResponse): Promise<boolean> {
    const url = new URL(req.url ?? '/', 'http://mock.invalid');
    const { pathname } = url;
    if (!/^\/(api\/v1|auth|__mock)\//.test(pathname)) return false;

    res.setHeader('Aegis-Request-ID', randomUUID());
    res.setHeader('Cache-Control', 'no-store');
    try {
      const [status, body] = await route(req, res, url);
      res.statusCode = status;
      if (body === undefined) res.end();
      else sendJson(res, body);
    } catch (error) {
      if (!(error instanceof Refusal)) throw error;
      res.statusCode = error.status;
      sendJson(res, error.body);
    }
    return true;
  };

  async function route(req: IncomingMessage, res: ServerResponse, url: URL): Promise<Reply> {
    const method = req.method ?? 'GET';
    const { pathname } = url;
    const path = pathname.replace(/^\/api\/v1/, '');

    if (pathname === '/auth/login') {
      openSession(res, 'demo-operator');
      res.setHeader('Location', '/');
      return [302];
    }
    if (path === '/session' && method === 'GET') {
      return [200, { methods: ['reader_token', 'oidc'], demo: true }];
    }
    if (path === '/session' && method === 'POST') {
      requireOrigin(req);
      const { reader_token: token } = await readBody(req, ['reader_token']);
      if (typeof token !== 'string' || !(token in personas))
        throw new Refusal(401, 'unauthenticated');
      return [200, openSession(res, token).me];
    }

    const cookie = /(?:^|;\s*)aegis_mock_session=([^;]+)/.exec(req.headers.cookie ?? '')?.[1] ?? '';
    const world = sessions.get(cookie);
    if (!world) throw new Refusal(401, 'unauthenticated');

    if (pathname.startsWith('/__mock/')) {
      return control(world, pathname.slice('/__mock'.length), await readBody(req), () => {
        sessions.delete(cookie);
      });
    }

    if (method !== 'GET') {
      requireOrigin(req);
      if (req.headers['x-csrf-token'] !== world.me.csrf_token) {
        throw new Refusal(403, 'csrf_required');
      }
    }
    if (path === '/session' && method === 'DELETE') {
      sessions.delete(cookie);
      res.setHeader('Set-Cookie', `${COOKIE}=; Path=/; HttpOnly; SameSite=Lax; Max-Age=0`);
      return [204];
    }
    if (path === '/me') return [200, world.me];

    if (options.live && Date.now() - lastAddition > 9000) {
      lastAddition = Date.now();
      world.addDeniedCalls(1);
    }
    world.sweep();
    return serve(world, req, method, path, url.searchParams);
  }

  function openSession(res: ServerResponse, persona: string): World {
    const chosen = personas[persona];
    if (!chosen) throw new Refusal(401, 'unauthenticated');
    const id = randomUUID();
    const world = new World(chosen, randomUUID(), Date.now());
    sessions.set(id, world);
    res.setHeader('Set-Cookie', `${COOKIE}=${id}; Path=/; HttpOnly; SameSite=Lax`);
    return world;
  }
}

async function serve(
  world: World,
  req: IncomingMessage,
  method: string,
  path: string,
  query: URLSearchParams,
): Promise<Reply> {
  const [, section, id, action] = path.split('/').map(decodeURIComponent);
  const roles = world.me.roles as string[];
  const need = (...allowed: string[]) => {
    if (!roles.some((role) => allowed.includes(role))) throw new Refusal(403, 'forbidden');
  };
  const everyone = roles.includes('analyst') || roles.includes('operator');

  switch (`${method} ${section ?? ''}${id ? '/:id' : ''}${action ? `/${action}` : ''}`) {
    case 'GET events': {
      need('analyst', 'operator', 'developer');
      return [200, listEvents(world, query, everyone)];
    }
    case 'GET calls': {
      need('analyst', 'operator', 'developer');
      return [200, listCalls(world, query, everyone)];
    }
    case 'GET calls/:id': {
      const call = world.calls.get(id ?? '');
      // A reviewer needs the call behind a review, and no other.
      const reviewer = roles.includes('reviewer') && call?.approval_id;
      if (!call || !(everyone || reviewer || world.owns(call.agent))) {
        throw new Refusal(404, 'not_found');
      }
      return [200, world.callDetail(call)];
    }
    case 'POST calls/:id/reconcile': {
      need('operator');
      const call = world.calls.get(id ?? '');
      if (!call) throw new Refusal(404, 'not_found');
      const body = await readBody(req, ['effect', 'receipt_ref']);
      const { effect, receipt_ref: receipt } = body;
      if (typeof receipt !== 'string' || !RECEIPT.test(receipt))
        throw new Refusal(400, 'invalid_request');
      if (effect !== 'effect_confirmed' && effect !== 'no_effect') {
        throw new Refusal(400, 'invalid_request');
      }
      if (call.state !== 'unknown') throw new Refusal(409, 'not_unknown');
      world.reconcile(call, effect, receipt, world.me.display_name);
      return [200, world.callDetail(call)];
    }
    case 'GET agents':
      need('analyst', 'operator', 'developer');
      return [200, { items: world.agents.filter((agent) => everyone || world.owns(agent.name)) }];
    case 'POST agents': {
      need('operator');
      const body = await readBody(req, ['name', 'owner_id', 'ttl_hours', 'renewable_days']);
      const { name, owner_id: ownerId, ttl_hours: ttl = 24, renewable_days: days = 0 } = body;
      const owner = world.people.find((person) => person.id === ownerId);
      if (typeof name !== 'string' || !NAME.test(name) || !UUID.test(String(ownerId))) {
        throw new Refusal(400, 'invalid_request');
      }
      if (!owner) throw new Refusal(422, 'unknown_owner');
      if (world.agents.some((agent) => agent.name === name)) throw new Refusal(409, 'name_taken');
      const now = iso(Date.now());
      const agent = {
        id: idOf(`agent:${name}:${world.me.csrf_token}`),
        name,
        status: 'active' as const,
        owner_id: owner.id,
        owner: owner.display_name,
        epoch: 1,
        etag: 'new-1',
        created_at: now,
        last_call_at: null,
        credentials: [],
        access: [],
      };
      world.agents.push(agent);
      world.recordAdmin('agent.created', { agent: name });
      return [201, issue(world, agent.id, ttlHours(ttl), renewableDays(days))];
    }
    case 'GET agents/:id':
      need('analyst', 'operator', 'developer');
      return [200, findAgent(world, id, everyone)];
    case 'PATCH agents/:id': {
      need('operator');
      const agent = findAgent(world, id, true);
      requireMatch(req, agent.etag);
      const { status, owner_id: ownerId } = await readBody(req, ['status', 'owner_id']);
      if (status === 'active' || status === 'disabled') {
        agent.status = status satisfies AgentStatus;
        if (status === 'disabled') {
          // The server ends the chain in the database.
          for (const c of agent.credentials) c.renewable_until = null;
        }
        world.recordAdmin(status === 'active' ? 'agent.enabled' : 'agent.disabled', {
          agent: agent.name,
        });
      }
      const owner = world.people.find((person) => person.id === ownerId);
      if (owner) {
        agent.owner = owner.display_name;
        agent.owner_id = owner.id;
        world.recordAdmin('agent.owner_changed', { agent: agent.name });
      }
      world.touch(agent);
      world.refreshAccess();
      return [200, agent];
    }
    case 'POST agents/:id/rotate': {
      need('operator');
      const agent = findAgent(world, id, true);
      requireMatch(req, agent.etag);
      const { ttl_hours: ttl = 24, renewable_days: days = 0 } = await readBody(req, [
        'ttl_hours',
        'renewable_days',
      ]);
      world.recordAdmin('agent.rotated', { agent: agent.name });
      return [200, issue(world, agent.id, ttlHours(ttl), renewableDays(days))];
    }
    case 'GET people':
      need('operator');
      return [200, { items: world.people }];
    case 'GET integrations':
      need('analyst', 'operator', 'developer');
      return [200, { items: world.integrations }];
    case 'GET policies':
      need('analyst', 'operator');
      return [
        200,
        {
          active_revision: world.active.revision,
          items: world.policies
            .map(({ etag: _etag, document: _document, labels: _labels, ...summary }) => summary)
            .slice(-100)
            .reverse(),
        },
      ];
    case 'GET policies/:id': {
      need('analyst', 'operator');
      const policy =
        id === 'active' ? world.active : world.policies.find((each) => each.revision === id);
      if (!policy) throw new Refusal(404, 'not_found');
      return [200, policy];
    }
    case 'POST policies/:id': {
      if (id !== 'preview' && id !== 'dry-run') throw new Refusal(404, 'not_found');
      need('operator');
      const document = await readDocument(req);
      const checked = world.check(document);
      if (id === 'preview') {
        const changes = checked.valid ? world.compare(document) : [];
        changes.sort((a, b) => Number(b.widens) - Number(a.widens));
        return [200, { ...checked, changes }];
      }
      const nothing = { examined: [], same: 0, stricter: 0, wider: 0, calls: [], omitted: 0 };
      return [200, { ...checked, ...(checked.valid ? world.dryRun(document) : nothing) }];
    }
    case 'POST policies': {
      need('operator');
      requireMatch(req, world.active.etag);
      const document = await readDocument(req);
      const problems = world.problems(document);
      if (problems.length > 0) throw new Refusal(422, 'policy_invalid', { problems });
      const policy = world.addPolicy(document, world.me.display_name, Date.now());
      for (const approval of world.approvals.values()) {
        if (approval.state === 'pending' || approval.state === 'approved') {
          world.settle(approval, 'invalidated', {});
        }
      }
      world.recordAdmin('policy.published', { policy_revision: policy.revision });
      return [201, policy];
    }
    case 'GET approvals': {
      need('reviewer', 'analyst', 'operator');
      const all = [...world.approvals.values()];
      // An approval that the agent has not used yet is open as well.
      const isOpen = (each: StoredApproval) => ['pending', 'approved'].includes(each.state);
      const open = all
        .filter(isOpen)
        .sort((a, b) => a.expires_at.localeCompare(b.expires_at))
        .slice(0, 100);
      const decided = all
        .filter((each) => !isOpen(each))
        .sort((a, b) => b.created_at.localeCompare(a.created_at))
        .slice(0, 50);
      const state = query.get('state');
      if (query.size > 1 || (state !== null && state !== 'open' && state !== 'decided')) {
        throw new Refusal(400, 'invalid_request');
      }
      const chosen =
        state === 'open' ? open : state === 'decided' ? decided : [...open, ...decided];
      return [200, { items: chosen.map((each) => world.approvalView(each)) }];
    }
    case 'GET approvals/:id':
      need('reviewer', 'analyst', 'operator');
      return [200, world.approvalView(findApproval(world, id))];
    case 'POST approvals/:id/vote': {
      need('reviewer', 'operator');
      if (!roles.includes('reviewer')) throw new Refusal(403, 'operator_cannot_review');
      const approval = findApproval(world, id);
      const { vote, reason } = await readBody(req, ['vote', 'reason']);
      if (vote !== 'approve' && vote !== 'reject') throw new Refusal(400, 'invalid_request');
      if (typeof reason !== 'string' || !REASONS[vote].includes(reason)) {
        throw new Refusal(400, 'invalid_request');
      }
      if (approval.blocked) throw new Refusal(403, approval.blocked);
      if (approval.state === 'expired') throw new Refusal(410, 'approval_expired');
      if (approval.state === 'invalidated') throw new Refusal(409, 'invalidated');
      if (approval.state !== 'pending') throw new Refusal(409, 'already_decided');
      requireMatch(req, approval.etag);
      decide(world, approval, vote, world.me.display_name, reason);
      return [200, world.approvalView(approval)];
    }
    case 'GET health':
      need('analyst', 'operator');
      return [200, world.health()];
    default:
      throw new Refusal(404, 'not_found');
  }
}

/** Test controls. They play the other people and the passing of time. */
function control(world: World, path: string, body: Json, endSession: () => void): Reply {
  const approval = () => findApproval(world, idOf(`approval:${String(body['name'])}`));
  switch (path) {
    case '/events':
      world.addDeniedCalls(Number(body['count']));
      return [204];
    case '/session/end':
      endSession();
      return [204];
    case '/approval/request':
      world.addReview(String(body['name']));
      return [204];
    case '/approval/decide': {
      const vote = body['vote'] as Vote;
      decide(world, approval(), vote, 'other-reviewer', REASONS[vote][0] ?? '');
      return [204];
    }
    case '/approval/change': {
      const record = approval();
      record.ticket_url = 'https://tickets.example.test/moved';
      world.touch(record);
      return [204];
    }
    case '/approval/expire-in':
      approval().expires_at = iso(Date.now() + Number(body['ms']));
      return [204];
    case '/approval/use':
      world.useApproval(approval());
      return [204];
    case '/event/tamper':
      world.tamper(idOf(`call:${String(body['call'])}`), String(body['kind']));
      return [204];
    case '/feed/window':
      world.feedWindow = Number(body['size']);
      return [204];
    case '/rejection':
      world.recordRejection('report-bot', String(body['code']));
      return [204];
    case '/agent/change': {
      const agent = world.agents.find((each) => each.name === body['name']);
      if (agent) world.touch(agent);
      return [204];
    }
    case '/agent/status': {
      const agent = world.agents.find((each) => each.name === body['name']);
      if (!agent) throw new Refusal(404, 'not_found');
      agent.status = body['status'] as AgentStatus;
      world.touch(agent);
      return [204];
    }
    case '/agent/expire': {
      const agent = world.agents.find((each) => each.name === body['name']);
      for (const credential of agent?.credentials ?? []) credential.expires_at = String(body['at']);
      return [204];
    }
    case '/policy/publish':
      for (let left = Number(body['count'] ?? 1); left > 0; left -= 1) {
        world.addPolicy(world.active.document, 'other-operator', Date.now());
      }
      return [204];
    case '/policy/conditions':
      world.addConditions();
      return [204];
    case '/policy/large':
      world.addManyRules(Number(body['rules']));
      return [204];
    case '/call/settle': {
      const call = world.calls.get(idOf(`call:${String(body['name'])}`));
      if (!call) throw new Refusal(404, 'not_found');
      Object.assign(call, {
        state: 'succeeded',
        reason: 'completed',
        completed_at: iso(Date.now()),
      });
      world.recordCall(call.call_id, 'call.succeeded');
      return [204];
    }
    case '/call/reconcile': {
      const call = world.calls.get(idOf(`call:${String(body['name'])}`));
      if (!call) throw new Refusal(404, 'not_found');
      world.reconcile(call, String(body['effect']), 'rcpt-of-another', 'other-operator');
      return [204];
    }
    case '/health': {
      const {
        ready,
        dispatch,
        outdated_integrations: outdated,
        database,
      } = body as Partial<Health>;
      if (ready !== undefined) world.ready = ready;
      if (dispatch) world.dispatch = dispatch;
      if (outdated) world.outdated = outdated;
      if (database) world.database = database;
      return [204];
    }
    case '/verification':
      Object.assign(world.verification, body);
      return [204];
    default:
      throw new Refusal(404, 'not_found');
  }
}

function decide(
  world: World,
  approval: StoredApproval,
  vote: Vote,
  reviewer: string,
  reason: string,
) {
  world.settle(approval, vote === 'approve' ? 'approved' : 'rejected', {
    reviewer,
    vote_reason: reason,
    voted_at: iso(Date.now()),
  });
}

const LABEL = /^[a-z][a-z0-9._-]{1,62}$/;
const UUID = /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/;
const callQuery: Record<string, RegExp> = {
  state:
    /^(denied|dispatching|succeeded|failed|abandoned|unknown|pending|approved|rejected|expired|invalidated|reconciled)$/,
  order: /^(newest|oldest)$/,
  limit: /^([1-9]\d?|100)$/,
  cursor: /^\d+$/,
};

/**
 * The cursor of the real server looks different. A client only sends it back.
 * For an owner a page examines a part of the history, so it can be short.
 */
function listCalls(world: World, query: URLSearchParams, everyone: boolean) {
  const known = [...query].every(
    ([name, value]) => query.getAll(name).length === 1 && callQuery[name]?.test(value),
  );
  const state = query.get('state');
  if (!known || state === null) throw new Refusal(400, 'invalid_request');
  const inState = [...world.calls.values()]
    .filter((call) => call.state === state)
    .sort((a, b) => b.created_at.localeCompare(a.created_at));
  if (query.get('order') === 'oldest') inState.reverse();
  const start = Number(query.get('cursor') ?? 0);
  const limit = Number(query.get('limit') ?? 50);
  const last = everyone ? Infinity : start + world.feedWindow;
  const found = inState
    .map((call, place) => ({ call, next: place + 1 }))
    .slice(start, last)
    .filter(({ call }) => everyone || world.owns(call.agent));
  const items = found.slice(0, limit);
  const next =
    found.length > limit ? items.at(-1)?.next : inState.length >= last ? last : undefined;
  return {
    items: items.map(({ call }) => world.callSummary(call)),
    next_cursor: next === undefined ? null : String(next),
    has_more: next !== undefined,
  };
}

const eventQuery: Record<string, RegExp> = {
  after_seq: /^\d+$/,
  before_seq: /^\d+$/,
  limit: /^([1-9]\d?|100)$/,
  from: /^\d{4}-\d\d-\d\dT[\d:.]+Z$/,
  to: /^\d{4}-\d\d-\d\dT[\d:.]+Z$/,
  agent: LABEL,
  tool: LABEL,
  call_id: /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/,
  decision: /^(deny|allow|require_approval)$/,
};

/** Refuses what the real server refuses, so a wrong query fails here first. */
function listEvents(world: World, query: URLSearchParams, everyone: boolean) {
  const after = query.get('after_seq');
  const before = query.get('before_seq');
  const known = [...query].every(
    ([name, value]) => query.getAll(name).length === 1 && eventQuery[name]?.test(value),
  );
  if (!known || (after !== null && before !== null)) throw new Refusal(400, 'invalid_request');
  const limit = Number(query.get('limit') ?? 50);
  const same = (name: string, value: string | null) =>
    query.get(name) === null || query.get(name) === value;
  const mine = (event: StoredEvent) =>
    (everyone || world.owns(event.agent)) && same('agent', event.agent);
  const matches = (event: StoredEvent) =>
    mine(event) &&
    same('tool', event.tool) &&
    same('call_id', event.call_id) &&
    same('decision', event.decision);

  // The same steps as internal/postgres/feed.go, on events numbered from 1.
  const { events } = world;
  const forward = after !== null;
  let low = forward ? Number(after) + 1 : 1;
  let high = before === null ? events.length : Math.min(events.length, Number(before) - 1);
  const page = { items: [] as EventRow[], next_after_seq: String(high) };
  const nothing = { ...page, next_before_seq: null, has_more: false };

  const from = query.get('from');
  if (from !== null) {
    const index = events.findIndex((event) => Date.parse(event.at) >= Date.parse(from));
    if (index === -1) return nothing;
    low = Math.max(low, index + 1);
  }
  const to = query.get('to');
  if (to !== null) {
    const index = events.findLastIndex((event) => Date.parse(event.at) < Date.parse(to));
    if (index === -1) return nothing;
    high = Math.min(high, index + 1);
  }
  if (!everyone || query.get('agent') !== null) {
    const own = events.slice(low - 1, Math.max(high, 0)).filter(mine);
    const next = forward ? own[0] : own.at(-1);
    if (!next) return nothing;
    if (forward) low = Number(next.seq);
    else high = Number(next.seq);
  }

  let [first, last] = [low, high];
  if (query.get('call_id') === null) {
    if (forward) last = Math.min(high, low + world.feedWindow - 1);
    else first = Math.max(low, high - world.feedWindow + 1);
  }
  const found = events.slice(first - 1, Math.max(last, 0)).filter(matches);
  if (!forward) found.reverse();
  page.items = found.slice(0, limit).map(eventRow);
  const end = page.items.at(-1)?.seq ?? '0';
  if (found.length > limit) {
    return forward
      ? { ...page, next_after_seq: end, next_before_seq: null, has_more: true }
      : { ...page, next_before_seq: end, has_more: true };
  }
  if (forward && last < high) {
    return { ...page, next_after_seq: String(last), next_before_seq: null, has_more: true };
  }
  if (!forward && first > low) {
    return { ...page, next_before_seq: String(first), has_more: true };
  }
  return { ...page, next_before_seq: null, has_more: false };
}

function issue(world: World, agentId: string, hours: number, days: number) {
  const agent = findAgent(world, agentId, true);
  for (const credential of agent.credentials) {
    if (credential.kind === 'rest_token') credential.state = 'revoked';
  }
  const expires = iso(Date.now() + hours * 3_600_000);
  agent.epoch += 1;
  agent.credentials.unshift({
    id: randomUUID(),
    kind: 'rest_token',
    hint: '00000000deadbeef',
    expires_at: expires,
    renewable_until: days === 0 ? null : iso(Date.now() + days * 86_400_000),
    state: 'active',
  });
  world.touch(agent);
  world.refreshAccess();
  // Shaped like a token, readable as a fake one, and accepted by nothing.
  const token = `aegis_agt_00000000deadbeef_synthetic-token-that-no-server-accepts-${String(agent.epoch)}`;
  return { agent, token, expires_at: expires };
}

function ttlHours(value: unknown): number {
  if (typeof value !== 'number' || !Number.isInteger(value) || value < 1 || value > 24) {
    throw new Refusal(400, 'invalid_request');
  }
  return value;
}

function renewableDays(value: unknown): number {
  if (typeof value !== 'number' || !Number.isInteger(value) || value < 0 || value > 90) {
    throw new Refusal(400, 'invalid_request');
  }
  return value;
}

function findAgent(world: World, id: string | undefined, everyone: boolean) {
  const agent = world.agents.find((each) => each.id === id);
  if (!agent || !(everyone || world.owns(agent.name))) throw new Refusal(404, 'not_found');
  return agent;
}

function findApproval(world: World, id: string | undefined): StoredApproval {
  const approval = world.approvals.get(id ?? '');
  if (!approval) throw new Refusal(404, 'not_found');
  return approval;
}

function requireMatch(req: IncomingMessage, etag: string): void {
  const sent = req.headers['if-match'];
  if (sent === undefined) throw new Refusal(428, 'precondition_required');
  if (sent !== `"${etag}"`) throw new Refusal(412, 'stale');
}

function requireOrigin(req: IncomingMessage): void {
  if (req.headers.origin !== `http://${req.headers.host ?? ''}`) {
    throw new Refusal(403, 'invalid_origin');
  }
}

/** Rejects unknown fields, as the real decoder does. */
async function readBody(req: IncomingMessage, allowed?: string[]): Promise<Json> {
  let text = '';
  for await (const chunk of req) text += String(chunk);
  let value: unknown;
  try {
    value = JSON.parse(text === '' ? '{}' : text);
  } catch {
    throw new Refusal(400, 'invalid_request');
  }
  if (typeof value !== 'object' || value === null || repeatsName(text)) {
    throw new Refusal(400, 'invalid_request');
  }
  if (allowed && Object.keys(value).some((key) => !allowed.includes(key))) {
    throw new Refusal(400, 'invalid_request');
  }
  return value as Json;
}

async function readDocument(req: IncomingMessage): Promise<PolicyDocument> {
  const { document } = await readBody(req, ['document']);
  // An unknown field is refused here. A missing one is a problem of the policy.
  const fits = (value: unknown, texts: string[], others: string[]): value is Json =>
    typeof value === 'object' &&
    value !== null &&
    Object.entries(value).every(
      ([name, each]) => others.includes(name) || (texts.includes(name) && typeof each === 'string'),
    );
  if (!fits(document, ['schema', 'id'], ['groups', 'rules'])) {
    throw new Refusal(400, 'invalid_request');
  }
  const { rules = [], groups = {} } = document;
  const texts = ['id', 'kind', 'agent_id', 'agent_group', 'integration_id', 'tool', 'effect'];
  if (
    !Array.isArray(rules) ||
    !rules.every((rule) => fits(rule, [...texts, 'reason'], ['params'])) ||
    typeof groups !== 'object' ||
    !Object.values(groups ?? {}).every(Array.isArray)
  ) {
    throw new Refusal(400, 'invalid_request');
  }
  // The server reads each ID as a UUID, so its letters may be capitals.
  const id = (value: unknown) => {
    if (typeof value !== 'string' || !UUID.test(value.toLowerCase())) {
      throw new Refusal(400, 'invalid_request');
    }
    return value.toLowerCase();
  };
  const read: Json = { ...document };
  if (document['groups']) {
    const lists = Object.entries(groups as Record<string, unknown[]>);
    read['groups'] = Object.fromEntries(lists.map(([name, members]) => [name, members.map(id)]));
  }
  if (document['rules']) {
    read['rules'] = rules.map((rule) => {
      const ids = ['agent_id', 'integration_id'].filter((name) => rule[name] !== undefined);
      return { ...rule, ...Object.fromEntries(ids.map((name) => [name, id(rule[name])])) };
    });
  }
  return read as unknown as PolicyDocument;
}

function sendJson(res: ServerResponse, body: unknown): void {
  res.setHeader('Content-Type', 'application/json');
  res.end(JSON.stringify(body));
}
