// The page shows which limit counts. The gateway decides it, in Go. Both pass the table in caps-at.json.
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { capsAt, nextSeason, seasonAt, strictGroups, usedUpBy } from '../src/caps.ts';

const { sell, cases } = JSON.parse(readFileSync(new URL('caps-at.json', import.meta.url), 'utf8'));
const set = (caps) => Object.fromEntries(Object.entries(caps).filter(([, v]) => v));

for (const c of cases) {
  test(c.name, () => assert.deepEqual(set(capsAt(c.tool === 'sell' ? sell : c.tool, c.group, new Date(c.now))), c.want));
}

test('the season that is on, and the next one', () => {
  const at = (now) => [seasonAt(sell, new Date(now))?.name, nextSeason(sell, new Date(now))?.name];
  assert.deepEqual(at('2027-01-05T00:00:00Z'), [undefined, 'winter']);
  assert.deepEqual(at('2027-01-15T00:00:00Z'), ['winter', 'spring']);
  assert.deepEqual(at('2027-01-20T00:00:00Z'), ['spring', 'repair']);
  assert.deepEqual(at('2027-04-01T00:00:00Z'), [undefined, undefined]);
  assert.equal(seasonAt({ seasons: [{ name: 'x', from: 'soon', to: 'later' }] }, new Date()), undefined);
});

test('how many players can use up a limit for the game', () => {
  const by = (now, k = 'game_per_day_amount') => usedUpBy(sell, k, new Date(now)).players;
  assert.equal(by('2027-01-05T00:00:00Z'), 1667); // 1,000,000 and 600 each
  assert.equal(by('2027-01-15T00:00:00Z'), 3334); // 5,000,000 and 1,500 each
  assert.equal(by('2027-01-05T00:00:00Z', 'game_per_day_calls'), 1000);
  assert.equal(usedUpBy(sell, 'game_per_day_amount', new Date('2027-01-15T00:00:00Z')).largest, 1500);
  assert.equal(usedUpBy({ caps: { per_day_calls: 5 } }, 'game_per_day_calls', new Date()), undefined);
});

test('a group that may do less than everybody else', () => {
  assert.deepEqual(strictGroups(sell), []);
  const t = { caps: { per_day_calls: 20, cooldown_seconds: 60 }, caps_by_group: { a: { per_day_calls: 5 }, b: { cooldown_seconds: 90 }, c: { per_day_calls: 20 } } };
  assert.deepEqual(strictGroups(t), [{ group: 'a', limit: 'per_day_calls' }, { group: 'b', limit: 'cooldown_seconds' }]);
});
