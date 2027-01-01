import type { Caps, Season, Tool } from './api';
import { own } from './own.ts'; // with its ending, so that the test runs this file as it is

export const playerLimits = ['per_day_amount', 'per_day_calls', 'cooldown_seconds'] as const;
export const gameLimits = ['game_per_day_amount', 'game_per_day_calls'] as const;
export const allLimits = [...playerLimits, ...gameLimits] as const;
export type Limit = (typeof allLimits)[number];

/** The season that is on at a time. It begins at from, and to is not part of it. */
export const seasonAt = (t: Tool, now: Date): Season | undefined =>
  t.seasons?.find((s) => Date.parse(s.from) <= now.getTime() && now.getTime() < Date.parse(s.to));

/** The season that begins next. */
export const nextSeason = (t: Tool, now: Date): Season | undefined =>
  t.seasons?.filter((s) => Date.parse(s.from) > now.getTime()).sort((a, b) => Date.parse(a.from) - Date.parse(b.from))[0];

/** Whether a allows less than b. Nothing set allows everything, and a longer pause allows less. */
export function stricter(k: Limit, a = 0, b = 0): boolean {
  if (!a || !b) return !!a && !b;
  return k === 'cooldown_seconds' ? a > b : a < b;
}

/**
 * What limits a player of a group at a time. '' means no group. The gateway decides this with CapsAt in Go. This is the
 * same for the texts of the page, and both are tested with test/caps-at.json. For each limit on its own, the
 * first of these that is set counts: the group in the season, the group, the season, the tool. But a season that is
 * stricter than the tool holds for a group too, unless the season names the group.
 */
export function capsAt(t: Tool, group: string, now: Date): Caps {
  const season = seasonAt(t, now);
  const inSeason: Caps = (group && own(season?.caps_by_group ?? {}, group)) || {};
  const always: Caps = (group && own(t.caps_by_group ?? {}, group)) || {};
  const out: Caps = { ...t.caps };
  for (const k of allLimits) {
    const all = season?.caps?.[k];
    const holds = stricter(k, all, t.caps?.[k]) && stricter(k, all, always[k]);
    out[k] = inSeason[k] || (!holds && always[k]) || all || t.caps?.[k];
  }
  return out;
}

const ofPlayer = { game_per_day_amount: 'per_day_amount', game_per_day_calls: 'per_day_calls' } as const;

/** How many players can use up a limit for the game in a day, if each has the largest limit that a player can have. */
export function usedUpBy(t: Tool, k: keyof typeof ofPlayer, now: Date): { players: number; largest: number } | undefined {
  const groups = ['', ...Object.keys(t.caps_by_group ?? {}), ...Object.keys(seasonAt(t, now)?.caps_by_group ?? {})];
  const largest = Math.max(...groups.map((g) => capsAt(t, g, now)[ofPlayer[k]] ?? 0));
  const game = capsAt(t, '', now)[k];
  return game && largest ? { players: Math.ceil(game / largest), largest } : undefined;
}

/** Groups that may do less than a player without one. Nobody can tell that player from one who was forgotten. */
export function strictGroups(t: Tool): { group: string; limit: Limit }[] {
  return Object.entries(t.caps_by_group ?? {}).flatMap(([group, c]) =>
    playerLimits.filter((k) => c[k] && stricter(k, c[k], t.caps?.[k])).map((limit) => ({ group, limit })));
}
