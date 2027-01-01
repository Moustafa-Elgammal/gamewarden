import { own } from './own.ts';

export { own };
export type Permission =
  | 'game.view' | 'tool.stop' | 'tool.draft' | 'tool.publish' | 'agent.revoke'
  | 'games.manage' | 'staff.manage' | 'log.view';
export type Access = Record<string, string>;
export interface Session { id: string; login: string; local: boolean; permissions: Permission[] }
export interface Role { id: string; name: string; permissions: Permission[]; ready_made: boolean }
export interface Game { id: string; name: string; permissions: Permission[]; approval: boolean; url?: string; key_id?: string }
export interface Status { state: 'ok' | 'unreachable' | 'key_refused' | 'unexpected'; manifest_version?: { id: number; tools: number } }
export interface Staff { id: string; login: string; access: Access; disabled: boolean; local: boolean; created_at: string }
export interface Entry { id: number; time: string; staff_id: string; login: string; action: string; game?: string; detail?: string }

export interface Param { type: string; enum?: string[]; min?: number; max?: number; optional?: boolean }
/** Limits that one player has, and limits for all players of the game together. Missing and 0 mean no limit. */
export interface PlayerCaps { cooldown_seconds?: number; per_day_calls?: number; per_day_amount?: number }
export interface SeasonCaps extends PlayerCaps { game_per_day_calls?: number; game_per_day_amount?: number }
export interface Caps extends SeasonCaps { amount_param?: string }
export type Groups<T = PlayerCaps> = Record<string, T>;
export interface Season { name: string; from: string; to: string; caps?: SeasonCaps; caps_by_group?: Groups }
export interface Economy { flow: string; unit: string; result_field?: string }
export interface Tool {
  name: string; description: string; tier: string; confirm?: boolean; backend?: string;
  caps?: Caps; caps_by_group?: Groups; seasons?: Season[]; economy?: Economy;
  http: { method: string; url: string };
  params?: Record<string, Param>;
}
export interface Manifest { version: number; game?: string; tools: Tool[]; groups?: string[] }
export interface Version { id: number; actor: string; created_at: string; tools: number; active: boolean }
export interface Live { version: Version; manifest: Manifest }
export interface Change {
  id: string; title: string; state: 'draft' | 'published' | 'discarded'; rev: number; tools: number; base: number;
  author: string; updated_by: string; updated_at: string; version?: number;
  publish?: 'yes' | 'forbidden' | 'second_person'; manifest?: Manifest;
}
export interface Switch { tool?: string; player?: string }
export interface Usage { tool: string; ok: number; denied: number; error: number; players: number }
export interface Event { id: number; time: string; player: string; tool: string; tier: string; outcome: string; code?: string }
export interface Active { player: string; last_seen: string; ok: number; denied: number; error: number; tools: string[] }
export interface Agent { id: string; player: string; client_name: string; scope: string; created_at: string }

const messages: Record<string, string> = {
  signed_out: 'You are signed out. Sign in again.',
  forbidden: 'Your role does not allow this.',
  not_found: 'This no longer exists. Reload the page.',
  exists: 'That name or id is taken. Choose another one.',
  last_admin: 'This is the last admin. Make somebody else an admin of all games first.',
  portal_key_replaced: 'Nothing was stored, because this portal’s secret is not the one its database uses. If the secret is being replaced, try again in some minutes. If this stays, tell the person who runs the portal.',
  changed_meanwhile: 'Somebody else changed this meanwhile. Reload the page to see it.',
  live_changed: 'Another version went live meanwhile. Reload the page and compare again.',
  second_person: 'This game needs a second person to publish. Ask somebody who did not edit this draft.',
  gateway_unreachable: 'The game’s gateway does not answer.',
  gateway_key_refused: 'The gateway refuses the admin key. An admin can enter the current one under Games.',
  gateway_busy: 'The gateway could not answer in time. Try a shorter period, or try again in a moment.',
  gateway_error: 'The gateway gave an unexpected answer. It may be an older version.',
  above_you: 'You cannot give, change or reset more than you are allowed to do yourself.',
  in_use: 'Somebody has this role, or an open invite gives it. Change that first.',
  wrong_login: 'That did not work. Check your email, your password and the code. A code works once, and after five wrong tries the account is locked for 15 minutes.',
  wrong_code: 'The code from the app is not right. Wait for the next one, and check that your phone sets its clock by itself.',
  setup_expired: 'This took too long. Scan the new code below, and try again.',
  link_invalid: 'This link was used or has expired. Ask an admin for a new one.',
  already_staff: 'Somebody has an account with this email already. Sign in, or ask an admin for a reset link.',
  busy: 'The portal is busy. Try again in a moment.',
  slow_down: 'That was too much at once. Wait a minute, then try again.',
  too_many_drafts: 'You saved drafts very often in the last hour. Wait some minutes, then try again.',
  unclear: 'The gateway gave no clear answer, so this may have happened. Reload the page and check before you try again.',
  sign_in_unavailable: 'The studio’s sign-in service does not answer. Try again in a moment.',
  not_available: 'This gateway does not offer this.',
  temporarily_unavailable: 'The portal cannot reach its database. Try again in a moment.',
};

export class ApiError extends Error {
  code: string;
  constructor(code: string, detail?: string) {
    super(detail ?? own(messages, code) ?? 'Something went wrong. Try again.');
    this.code = code;
  }
}

/** A field that the gateway does not know, in words. In YAML the gateway also says the line, so that stays. */
function strange(detail?: string) {
  const [, field] = /^(?!.*decode yaml).*unknown field "([^"]+)"/s.exec(detail ?? '') ?? [];
  return field ? `This gateway does not know the setting “${field}”, so nothing was saved. It may be an earlier version, or the name has a mistake.` : detail;
}

export async function api<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch('/api' + path, body === undefined ? { method }
      : { method, headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
  } catch {
    throw new ApiError('offline', 'The portal does not answer. Check your connection.');
  }
  if (res.status === 204) return undefined as T;
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(data.error ?? '', strange(data.detail));
  return data as T;
}
