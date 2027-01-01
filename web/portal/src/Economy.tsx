import { useEffect, useRef, useState } from 'react';
import { api, ApiError, type Live } from './api';
import { moment } from './time';
import { Badge, count, Empty, Fold, link, Loading, Problem, Select, Table, useLoad } from './ui';
import { Icon } from './icons';
import { add, minus, plus, showSum, type Sum } from './sum';

interface Row { day: string; tool: string; unit: string; flow: string; calls: number; total: number; unknown_calls: number; unmeasured: number }
interface Today { tool: string; calls: number; amount: number; unknown_calls?: number; unknown_amount?: number; calls_cap: number; amount_cap: number }
interface Answer { from: string; to: string; rows: Row[] | null; today: Today[] | null }

function groupBy(rows: Row[], name: (r: Row) => string) {
  const out = new Map<string, Row[]>();
  for (const r of rows) out.set(name(r), [...(out.get(name(r)) ?? []), r]);
  return out;
}
const n = (number: number, one: string) => `${count(number)} ${one}${number === 1 ? '' : 's'}`;
const totalOf = (rows: Row[]) => add(rows.map((r) => r.total));
const sum = (rows: Row[], k: 'calls' | 'unknown_calls' | 'unmeasured') => rows.reduce((s, r) => s + r[k], 0);
const dayName = (day: string) => new Date(day + 'T00:00:00Z').toLocaleDateString(undefined, { day: 'numeric', month: 'short', timeZone: 'UTC' });
const midnight = () => new Date(new Date().setUTCHours(24, 0, 0, 0)).toISOString();

/** What agents did to the game's economy: today against the limits for all players, then the totals. */
export function Economy({ id }: { id: string }) {
  const [days, setDays] = useState('30');
  return <Numbers key={days} id={id} days={days} setDays={setDays} />;
}

function Numbers({ id, days, setDays }: { id: string; days: string; setDays: (d: string) => void }) {
  const { data, error } = useLoad(async () => {
    try {
      return await api<Answer>('GET', `/games/${id}/read/economy?days=${days}`);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'not_available') return null; // an earlier version
      throw e;
    }
  }, 60);
  // Only for the name of what is counted. Without it the numbers are still right.
  const tools = useLoad(() => api<Live>('GET', `/games/${id}/read/tools`));
  if (data === null) {
    return <Empty icon="economy">This game’s gateway is an earlier version and does not count this yet. The page fills itself once the gateway is updated. Everything else in the portal works as before.</Empty>;
  }
  const units = groupBy(data?.rows ?? [], (r) => r.unit);
  const what = new Map(tools.data?.manifest.tools.map((t) => [t.name, t.caps?.amount_param]));
  if (!data && error) return <Problem text={error} />;
  const counted = tools.data?.manifest.tools.some((t) => t.economy);
  return (
    <>
      <Problem text={error} />
      <section>
        <h2>Today, all players together</h2>
        {!data && <Loading />}
        {data && <TodayPart id={id} today={data.today} what={what} />}
      </section>
      <section>
        <div className="title"><h2>What came in and went out</h2><div className="filters flush"><Select label="Days" value={days} set={setDays} options={[['7', 'Last 7 days'], ['30', 'Last 30 days'], ['90', 'Last 90 days']]} /></div></div>
        {!data && <Loading rows={4} />}
        {data && units.size === 0 && (
          <Empty icon="economy">{counted ? `No agent used a tool that is counted from ${dayName(data.from)} to ${dayName(data.to)}.`
            : 'No tool says what it brings into the game or takes out of it. Set “Effect on the game’s economy” in the form of a tool, and this page adds it up from then on.'}</Empty>
        )}
        {data && [...units].sort(([a], [b]) => a.localeCompare(b)).map(([unit, rows]) => <Unit key={unit} unit={unit} rows={rows} from={data.from} to={data.to} />)}
        {units.size > 0 && <p className="muted">Days are UTC days. No player is stored in these totals. They are for people to look at, and no limit depends on them.</p>}
      </section>
    </>
  );
}

const near = 0.8;
/** How much of its limits a tool has used, the largest part first. */
const part = (t: Today) => Math.max(t.calls_cap ? t.calls / t.calls_cap : 0, t.amount_cap ? t.amount / t.amount_cap : 0);

function TodayPart({ id, today, what }: { id: string; today: Today[] | null; what: Map<string, string | undefined> }) {
  if (!today) return <Empty icon="info">This gateway cannot tell what was used today.</Empty>;
  const limited = today.filter((t) => t.calls_cap || t.amount_cap).sort((a, b) => part(b) - part(a));
  const free = today.filter((t) => !t.calls_cap && !t.amount_cap);
  const full = limited.filter((t) => part(t) >= 1);
  const close = limited.filter((t) => part(t) >= near && part(t) < 1);
  const list = (ts: Today[]) => ts.map((t) => t.tool).join(', ');
  return (
    <>
      {(full.length > 0 || close.length > 0) && (
        <div className="notice look">
          {full.length > 0 && <p><strong>Used up: {list(full)}.</strong> Agents are refused until {moment(midnight())}.</p>}
          {close.length > 0 && <p><strong>Almost used up: {list(close)}.</strong> When nothing is left, agents are refused until {moment(midnight())}.</p>}
          <p>Look at <a href={link(id, 'activity', { tool: (full[0] ?? close[0])!.tool, from: 'today' })}>who used it</a> before you raise a limit.</p>
        </div>
      )}
      {limited.length > 0 && !full.length && !close.length && <p className="calm"><Icon name="check" />No limit for all players together is close to used up.</p>}
      {limited.length > 0 && (
        <Table label="Today against the limits" head={['Tool', 'Used today']}>
          {limited.map((t) => (
            <tr key={t.tool}>
              <th scope="row"><a href={link(id, 'activity', { tool: t.tool, from: 'today' })}>{t.tool}</a></th>
              <td>
                {t.amount_cap > 0 && <Meter used={t.amount} cap={t.amount_cap} unit={what.get(t.tool) ?? 'units'} unclear={t.unknown_amount} />}
                {t.calls_cap > 0 && <Meter used={t.calls} cap={t.calls_cap} unit="calls" unclear={t.unknown_calls} />}
              </td>
            </tr>
          ))}
        </Table>
      )}
      {limited.length > 0 && <p className="muted">The next day starts on {moment(midnight())}.</p>}
      {!limited.length && <p className="muted">No tool has a limit for all players together, so nothing stops many players who do a little each. You can set one in the form of a tool.</p>}
      {free.length > 0 && (
        <Fold title="Tools without such a limit" note={String(free.length)}>
          <ul className="by-group">{free.map((t) => (
            <li key={t.tool}><strong>{t.tool}:</strong> {t.calls ? `${n(t.calls, 'call')} today${t.amount ? `, ${count(t.amount)} ${what.get(t.tool) ?? 'units'}` : ''}${t.unknown_calls ? `. For ${n(t.unknown_calls, 'call')} nobody knows if it happened` : ''}` : 'not used today'}</li>
          ))}</ul>
        </Fold>
      )}
    </>
  );
}

function Meter({ used, cap, unit, unclear }: { used: number; cap: number; unit: string; unclear?: number }) {
  const share = used / cap;
  return (
    <div className="meter">
      <div className="track" aria-hidden="true"><i className={share >= near ? 'warn' : undefined} style={{ width: `${Math.min(100, 100 * share)}%` }} /></div>
      <span>{count(used)} of {count(cap)} {unit} ({Math.floor(100 * share)}%) {share >= 1 ? <Badge tone="warn" icon="warn">Used up</Badge> : share >= near && <Badge tone="warn" icon="warn">Almost used up</Badge>}</span>
      {!!unclear && <small>{count(unclear)} of it is from calls that were cut off. Nobody knows if the game did them.</small>}
    </div>
  );
}

interface Day { day: string; in: Sum; out: Sum; missing: number }

/** Every day of the period, also those on which nothing happened. */
function byDay(rows: Row[], from: string, to: string): Day[] {
  const out: Day[] = [];
  const end = Date.parse(to);
  for (let t = Date.parse(from); t <= end && out.length < 400; t += 864e5) out.push({ day: new Date(t).toISOString().slice(0, 10), in: add([]), out: add([]), missing: 0 });
  const at = new Map(out.map((d) => [d.day, d]));
  for (const r of rows) {
    const d = at.get(r.day);
    if (!d) continue;
    if (r.flow === 'in' || r.flow === 'out') d[r.flow] = plus(d[r.flow], r.total);
    d.missing += r.unknown_calls + r.unmeasured;
  }
  return out;
}

function Unit({ unit, rows, from, to }: { unit: string; rows: Row[]; from: string; to: string }) {
  const into = totalOf(rows.filter((r) => r.flow === 'in'));
  const out = totalOf(rows.filter((r) => r.flow === 'out'));
  const unknown = sum(rows, 'unknown_calls');
  const unmeasured = sum(rows, 'unmeasured');
  const days = byDay(rows, from, to);
  const first = rows.reduce((a, r) => (r.day < a ? r.day : a), rows[0]!.day);
  const tools = [...groupBy(rows, (r) => `${r.tool} ${r.flow}`).values()].sort((a, b) => totalOf(b).n - totalOf(a).n);
  return (
    <div className="unit">
      <h3>{unit}</h3>
      <dl className="numbers">
        <div><dt>Came in</dt><dd>{showSum(into)}</dd></div>
        <div><dt>Went out</dt><dd>{showSum(out)}</dd></div>
        <div><dt>Difference</dt><dd>{showSum(minus(into, out), true)}</dd></div>
      </dl>
      {unknown + unmeasured > 0 && (
        <p className="notice">
          <strong>Not in these totals:</strong> {[
            unknown > 0 && `${n(unknown, 'call')} that ${unknown === 1 ? 'was' : 'were'} cut off, so nobody knows if the game did ${unknown === 1 ? 'it' : 'them'}`,
            unmeasured > 0 && `${n(unmeasured, 'call')} that worked, but the game’s answer had no number to count`].filter(Boolean).join(', and ')}. The real totals may be higher.
        </p>
      )}
      <Chart unit={unit} days={days} />
      <Table label={`${unit} by tool`} head={['Tool', 'Direction', 'Calls that count', 'Total']} wide={['Calls that count']}>
        {tools.map((list) => (
          <tr key={`${list[0]!.tool} ${list[0]!.flow}`}>
            <th scope="row">{list[0]!.tool}</th>
            <td>{list[0]!.flow === 'in' ? 'In' : list[0]!.flow === 'out' ? 'Out' : list[0]!.flow}</td>
            <td className="num wide">{count(sum(list, 'calls') - sum(list, 'unmeasured'))}</td>
            <td className="num">{showSum(totalOf(list))}</td>
          </tr>
        ))}
      </Table>
      <Fold title={`${unit} by day, as a table`}>
        <Table label={`${unit} by day`} head={['Day', 'In', 'Out', 'Difference', 'Not in the totals']} wide={['Not in the totals']}>
          {days.filter((d) => d.in.n || d.out.n || d.missing).reverse().map((d) => (
            <tr key={d.day}>
              <th scope="row" className="nowrap">{dayName(d.day)}{d.day === to && <small> so far</small>}</th>
              <td className="num">{showSum(d.in)}</td><td className="num">{showSum(d.out)}</td><td className="num">{showSum(minus(d.in, d.out), true)}</td>
              <td className="wide">{d.missing ? n(d.missing, 'call') : ''}</td>
            </tr>
          ))}
        </Table>
        <p className="muted">Days on which nothing happened are left out.</p>
      </Fold>
      {first > from && <p className="muted">The first day with numbers is {dayName(first)}. Before that nothing was used, or nothing was counted yet.</p>}
    </div>
  );
}

/** 1, 2 or 5 and zeros: a step that gives at most three lines up to max. */
function step(max: number) {
  const rough = max / 2;
  const ten = 10 ** Math.floor(Math.log10(rough || 1));
  return Math.max(1, [1, 2, 5, 10].map((x) => x * ten).find((x) => x >= rough)!);
}

const HEIGHT = 190;
const LEFT = 48;

/** In goes up from the line and out goes down, on one scale, so the two can be compared without the colors. */
function Chart({ unit, days }: { unit: string; days: Day[] }) {
  const box = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(0);
  const [on, setOn] = useState<number>();
  useEffect(() => {
    const look = new ResizeObserver(([e]) => setWidth(Math.floor(e!.contentRect.width)));
    look.observe(box.current!);
    return () => look.disconnect();
  }, []);
  const up = Math.max(0, ...days.map((d) => d.in.n));
  const down = Math.max(0, ...days.map((d) => d.out.n));
  const by = step(Math.max(up, down));
  const high = up ? Math.ceil(up / by) * by : 0;
  const low = down ? Math.ceil(down / by) * by : 0;
  if (!high && !low) return null;
  const y = (v: number) => 8 + ((high - v) / (high + low)) * (HEIGHT - 16);
  const lines: number[] = [];
  for (let v = -low; v <= high; v += by) lines.push(v);
  const band = Math.max(0, width - LEFT) / days.length;
  const bar = Math.max(1, Math.min(24, band - 2));
  const x = (i: number) => LEFT + band * i + (band - bar) / 2;
  // The end away from the line is round.
  const shape = (i: number, v: number) => {
    const [zero, end] = [y(0), y(v)];
    const r = Math.min(4, bar / 2, Math.abs(end - zero));
    const s = v > 0 ? 1 : -1;
    return `M${x(i)} ${zero}V${end + s * r}q0 ${-s * r} ${r} ${-s * r}h${bar - 2 * r}q${r} 0 ${r} ${s * r}V${zero}z`;
  };
  const at = (e: React.PointerEvent<SVGSVGElement>) => {
    const i = Math.floor((e.clientX - e.currentTarget.getBoundingClientRect().left - LEFT) / band);
    setOn(i >= 0 && i < days.length ? i : undefined);
  };
  const shown = days[on ?? days.length - 1]!;
  const last = shown === days.at(-1);
  const short = new Intl.NumberFormat(undefined, { notation: Math.max(high, low) < 1e15 ? 'compact' : 'scientific' });
  return (
    <figure className="chart">
      <figcaption><strong>By day</strong><span>{up > 0 && <><i className="in" />In, above the line</>}{up > 0 && down > 0 && <>&emsp;</>}{down > 0 && <><i className="out" />Out, below it</>}</span></figcaption>
      <div ref={box}>
        {width > 0 && (
          <svg viewBox={`0 0 ${width} ${HEIGHT + 20}`} height={HEIGHT + 20} role="img" aria-label={`${unit} by day. The same numbers are in the table below.`} onPointerMove={at} onPointerDown={at} onPointerLeave={() => setOn(undefined)}>
            {on !== undefined && <rect className="day" x={LEFT + band * on} y={0} width={band} height={HEIGHT} />}
            {lines.map((v) => <g key={v}><line className={v ? 'grid' : 'zero'} x1={LEFT} x2={width} y1={y(v)} y2={y(v)} /><text x={LEFT - 8} y={y(v) + 4} textAnchor="end">{short.format(Math.abs(v))}</text></g>)}
            {days.map((d, i) => <g key={d.day}>{d.in.n > 0 && <path className="in" d={shape(i, d.in.n)} />}{d.out.n > 0 && <path className="out" d={shape(i, -d.out.n)} />}</g>)}
            {[0, Math.floor((days.length - 1) / 2), days.length - 1].map((i, k) => <text key={k} x={k === 0 ? LEFT : k === 2 ? width : LEFT + band * (i + 0.5)} y={HEIGHT + 16} textAnchor={k === 0 ? 'start' : k === 2 ? 'end' : 'middle'}>{dayName(days[i]!.day)}</text>)}
          </svg>
        )}
      </div>
      <p className="reading"><strong>{dayName(shown.day)}{last && ', so far'}:</strong> {showSum(shown.in)} in, {showSum(shown.out)} out, difference {showSum(minus(shown.in, shown.out), true)}</p>
    </figure>
  );
}
