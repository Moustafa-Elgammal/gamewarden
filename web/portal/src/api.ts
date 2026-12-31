export type Permission =
  | 'game.view' | 'tool.stop' | 'tool.draft' | 'tool.publish' | 'agent.revoke'
  | 'games.manage' | 'staff.manage' | 'log.view';
export type Access = Record<string, string>;
export interface Session { id: string; login: string; permissions: Permission[] }
export interface Game { id: string; name: string; permissions: Permission[]; url?: string; key_id?: string }
export interface Status { state: 'ok' | 'unreachable' | 'key_refused' | 'unexpected'; manifest_version?: { id: number; tools: number } }
export interface Staff { id: string; login: string; access: Access; disabled: boolean; created_at: string }
export interface Entry { id: number; time: string; login: string; action: string; game?: string; detail?: string }

export const roles: Record<string, string> = {
  admin: 'Admin', tech_manager: 'Tech manager', team_lead: 'Team lead', viewer: 'Viewer',
};

const messages: Record<string, string> = {
  signed_out: 'You are signed out. Sign in again.',
  forbidden: 'Your role does not allow this.',
  not_found: 'This no longer exists. Reload the page.',
  exists: 'That id is taken. Choose another one.',
  last_admin: 'This is the last admin. Make somebody else an admin of all games first.',
  temporarily_unavailable: 'The portal cannot reach its database. Try again in a moment.',
};

export class ApiError extends Error {
  code: string;
  constructor(code: string, detail?: string) {
    super(detail ?? messages[code] ?? 'Something went wrong. Try again.');
    this.code = code;
  }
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
  if (!res.ok) throw new ApiError(data.error ?? '', data.detail);
  return data as T;
}
