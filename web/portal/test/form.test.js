import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { test } from 'node:test';
import { formOf, toolOf } from '../src/form.ts';
import { compare } from '../src/tool.ts';
import { unknownIn } from '../src/unknown.ts';
import { fromField, moment, toField } from '../src/time.ts';

const { sell } = JSON.parse(readFileSync(new URL('caps-at.json', import.meta.url), 'utf8'));
// Every field that a tool can have. 0 is the same as nothing, so it may go.
const full = {
  ...sell, description: 'Sell something.', tier: 'medium', confirm: true, backend: 'http',
  caps_by_group: { established: sell.caps_by_group.established, subscriber: sell.caps_by_group.subscriber, constructor: { per_day_calls: 3 } },
  seasons: [sell.seasons[0], { ...sell.seasons[1], to: '2027-01-25T00:00:30Z', caps: { per_day_calls: 99, game_per_day_calls: 90000 } }, sell.seasons[2]],
  economy: { flow: 'in', unit: 'coins', result_field: 'earned' },
  http: { method: 'POST', url: '/sell' },
  params: { quantity: { type: 'integer', min: 1, max: 1000 }, kind: { type: 'string', enum: ['a', 'b'], optional: true } },
};
const plain = (v) => JSON.parse(JSON.stringify(v));
const again = (t, change = {}) => plain(toolOf({ ...formOf(t), ...change }, t));

test('a tool that nobody changed keeps every field', () => assert.deepEqual(again(full), full));
test('what is counted stays without a limit', () => {
  const t = { ...full, caps: { amount_param: 'quantity' }, caps_by_group: undefined, seasons: undefined, economy: { flow: 'out', unit: 'coins' } };
  assert.deepEqual(again(t), plain(t));
});
test('a tool that only looks keeps its pause, also in a season', () => {
  const t = { ...full, tier: 'read', confirm: undefined, economy: undefined, caps: { cooldown_seconds: 5 }, caps_by_group: { vip: { cooldown_seconds: 2 } }, seasons: [{ ...sell.seasons[0], caps: { cooldown_seconds: 9 }, caps_by_group: undefined }] };
  assert.deepEqual(again(t), plain(t));
});

const wrong = (name, change, message) => test(name, () => assert.throws(() => toolOf({ ...formOf(full), ...change }, full), message));
const one = (s) => ({ seasons: [{ key: 1, name: 'x', from: '2027-01-10T00:00:00Z', to: '2027-01-11T00:00:00Z', caps: {}, groups: [], ...s }] });
wrong('a limit of a group needs one of the tool', { caps: { per_day_calls: '5' }, groups: [{ name: 'vip', caps: { per_day_amount: '9' } }], seasons: [] }, /Group vip: the tool itself has no limit for “Amount a day”/);
wrong('0 is not "no limit" for a group', { groups: [{ name: 'vip', caps: { per_day_amount: '0' } }] }, /Group vip, amount a day: enter 1 or more/);
wrong('a limit for all players needs one for each', { caps: { game_per_day_calls: '5' }, groups: [], seasons: [] }, /needs a limit of the same kind/);
wrong('a season without a name', one({ name: ' ' }), /needs a name/);
wrong('a season without an end', one({ to: '' }), /Season x: enter the day/);
wrong('a season that ends first', one({ to: '2027-01-09T00:00:00Z' }), /ends before it begins/);
wrong('a season with words', one({ caps: { per_day_amount: 'many' } }), /Season x, amount a day: enter a whole number/);
wrong('an economy without a unit', { unit: '' }, /say what is counted/);

// The container has every zone. Each test sets the one it is about.
const at = (zone, run) => { const was = process.env.TZ; process.env.TZ = zone; try { run(); } finally { process.env.TZ = was ?? 'UTC'; } };
test('a time goes through a field unchanged, in every zone', () => {
  for (const zone of ['UTC', 'Africa/Cairo', 'America/New_York', 'Asia/Kathmandu', 'Pacific/Kiritimati']) {
    at(zone, () => {
      for (const t of ['2027-01-10T00:00:00Z', '2027-03-28T02:30:00Z', '2027-07-01T23:59:30Z']) assert.equal(fromField(toField(t)), t, `${zone} ${t}`);
    });
  }
  assert.equal(toField('soon'), '');
  assert.equal(fromField(''), '');
});
test('a time has UTC next to it, and the day when it is another one', () => {
  const text = (zone) => { let out; at(zone, () => { out = moment('2027-01-10T00:00:00Z'); }); return out.replaceAll('\u202f', ' '); };
  assert.equal(text('UTC'), 'Jan 10, 2027, 12:00 AM UTC');
  assert.equal(text('Africa/Cairo'), 'Jan 10, 2027, 2:00 AM (12:00 AM UTC)');
  assert.equal(text('America/New_York'), 'Jan 9, 2027, 7:00 PM (Jan 10, 2027, 12:00 AM UTC)');
});

// A gateway may be newer than the portal. What it has is shown by its name, and nothing takes it away.
const newer = {
  ...full, per_region: { eu: 5 }, caps: { ...full.caps, per_week_calls: 7 },
  caps_by_group: { ...full.caps_by_group, subscriber: { ...full.caps_by_group.subscriber, burst: 2 }, only: { burst: 1 } },
  seasons: full.seasons.map((s) => ({ ...s, color: 'red', caps: { ...s.caps, burst: 3 }, caps_by_group: { subscriber: { per_day_calls: 99, burst: 4 } } })),
  economy: { ...full.economy, weight: 0.5 }, http: { ...full.http, timeout: null }, params: { ...full.params, quantity: { ...full.params.quantity, step: 5 } },
};
const paths = ['per_region', 'caps.per_week_calls', 'caps_by_group.subscriber.burst', 'caps_by_group.only.burst', 'seasons.winter.color', 'seasons.winter.caps.burst',
  'seasons.winter.caps_by_group.subscriber.burst', 'economy.weight', 'http.timeout', 'params.quantity.step'];

test('the form keeps and names every field that it does not know', () => {
  assert.deepEqual(again(newer), plain(newer));
  assert.deepEqual(paths.filter((p) => !unknownIn(newer).some(([path]) => path === p)), []);
  assert.deepEqual(unknownIn(full), []);
});

const m = (...tools) => ({ version: 1, tools });
const lines = (a, b) => compare(a, b).flatMap((d) => d.lines.map((l) => `${d.tool}: ${l.name}: ${l.before ?? '-'} > ${l.after ?? '-'}`));
test('a comparison names every field that it does not know', () => {
  assert.deepEqual(lines(m(newer), m(newer)), []);
  const all = lines(m(full), m(newer));
  for (const p of paths) assert.ok(all.some((l) => l.startsWith(`sell: ${p}: - > `)), p);
  assert.deepEqual(lines(m(newer), m({ ...newer, caps: { ...newer.caps, per_week_calls: 8 } })), ['sell: caps.per_week_calls: 7 > 8']);
  assert.deepEqual(lines({ ...m(full), regions: [1] }, { ...m(full), regions: [1, 2] }), ['The whole manifest: regions: [1] > [1,2]']);
});
test('a comparison says in words what changes for groups, seasons and the economy', () => {
  const was = { ...full, caps_by_group: undefined, seasons: undefined, economy: undefined };
  assert.deepEqual(lines({ ...m(was), groups: ['a'] }, { ...m({ ...was, caps_by_group: { vip: { per_day_amount: 600 } }, seasons: [full.seasons[0]], economy: full.economy }), groups: ['a', 'vip'] }).map((l) => l.replaceAll('\u202f', ' ')), [
    'sell: Group vip: - > Amount a day: 600',
    'sell: Season winter: - > From Jan 10, 2027, 12:00 AM UTC\nUntil Jan 20, 2027, 12:00 AM UTC\nAmount a day: 900\nAmount a day, all players: 5,000,000\nGroup subscriber: amount a day: 1,500',
    'sell: The game’s economy: - > Brings in coins, counted from earned in the game’s answer',
    'Groups of players: Names: a > a, vip',
  ]);
});
// Whatever one leaf of a manifest becomes, the comparison is never empty.
test('no change is ever shown as none', () => {
  const walk = (v, path, out = []) => {
    if (v && typeof v === 'object') for (const k of Object.keys(v)) walk(v[k], [...path, k], out);
    else out.push(path);
    return out;
  };
  const doc = { ...plain(m(newer, { ...full, name: 'other' })), game: 'g', groups: ['established', 'subscriber'], extra: { deep: [1] } };
  for (const path of walk(doc, [])) {
    for (const to of ['changed', undefined]) {
      const next = structuredClone(doc);
      const at = path.slice(0, -1).reduce((o, k) => o[k], next);
      if (to === undefined && Array.isArray(at)) at.splice(Number(path.at(-1)), 1);
      else if (to === undefined) delete at[path.at(-1)];
      else at[path.at(-1)] = to;
      if (path[0] === 'version' || (to === undefined && ['name', 'http'].includes(path.at(-1)))) continue;
      assert.notEqual(compare(doc, next).length, 0, `${path.join('.')} to ${to}`);
    }
  }
  assert.equal(compare(doc, { ...doc, tools: doc.tools.toReversed() })[0].tool, 'The order of the tools');
  assert.equal(compare(doc, { ...doc, version: 2 }).length, 1);
});

// One value of a tool changes, at any level, known or not. The comparison says so, also next to another change, and
// the form sends back what it got. A value that is the same as nothing (0, false, an empty text) is no change.
const { tool: everything } = JSON.parse(readFileSync(new URL('full-tool.json', import.meta.url), 'utf8'));
const leaves = (v, path = []) => (v && typeof v === 'object' ? Object.keys(v).flatMap((k) => leaves(v[k], [...path, k])) : [path]);
const place = (doc, path) => path.slice(0, -1).reduce((o, k) => o[k], doc);
// An empty {} says the same as nothing, and the form leaves it out.
const filled = (v) => {
  if (Array.isArray(v)) return v.map(filled);
  if (!v || typeof v !== 'object') return v;
  return Object.fromEntries(Object.entries(v).map(([k, x]) => [k, filled(x)]).filter(([, x]) => !(x && typeof x === 'object' && !Array.isArray(x) && !Object.keys(x).length)));
};
function changes(doc) {
  const out = [];
  for (const path of leaves(doc)) {
    const key = path.at(-1);
    const old = place(doc, path)[key];
    const values = [typeof old === 'number' ? old + 1 :  ['from', 'to'].includes(key) ? old.replace(':00Z', ':05Z').replace(':30Z', ':35Z') : `${old}x`, undefined];
    for (const to of typeof old === 'boolean' ? [undefined] : values) { // false is the same as missing
      if (to === undefined && (['name', 'description', 'tier', 'type', 'method', 'url', 'from', 'to', 'flow', 'unit'].includes(key))) continue; // never missing
      const next = structuredClone(doc);
      const at = place(next, path);
      if (to === undefined && Array.isArray(at)) at.splice(Number(key), 1);
      else if (to === undefined) delete at[key];
      else at[key] = to;
      out.push([`${path.join('.')} to ${to}`, next, path]);
    }
  }
  return out;
}
for (const backend of ['queue', 'http']) {
  const base = plain({ ...everything, backend });
  test(`every change of a tool is shown and kept, with ${backend}`, () => {
    assert.deepEqual(again(base), base);
    const all = changes(base);
    assert.ok(all.length > 100);
    for (const [what, next, path] of all) {
      if (path[0] === 'name') continue; // another name is another tool
      const alone = lines(m(base), m(next));
      const same = what === 'backend to undefined' && backend === 'http'; // http is what a tool without one has
      if (!same) assert.ok(alone.length > 0 && !alone.some((l) => l.includes('As the gateway has it')), `silent: ${what}`);
      const other = path[0] === 'description' ? { tier: 'safe' } : { description: 'Another text.' };
      if (!same) assert.ok(lines(m(base), m({ ...next, ...other })).length > lines(m(base), m({ ...base, ...other })).length, `silent next to another change: ${what}`);
      if (path[0] === 'caps' && /per_day|^cooldown/.test(path.at(-1)) && what.endsWith('undefined')) { // the limits for a group and a season need it
        assert.throws(() => again(next), /has no limit for|needs a limit of the same kind/, what);
        continue;
      }
      assert.deepEqual(filled(again(next)), filled(next), `dropped: ${what}`);
      assert.deepEqual(filled(again(next, other)), filled({ ...next, ...other }), `dropped next to another change: ${what}`);
    }
  });
}
test('the order of the tools is shown next to another change', () => {
  const [a, b] = [{ ...full, name: 'a' }, { ...full, name: 'b' }];
  assert.ok(compare(m(a, b), m({ ...b, tier: 'safe' }, a)).some((d) => d.tool === 'The order of the tools'));
  assert.ok(!compare(m(a, b), m(b)).some((d) => d.tool === 'The order of the tools'));
});
