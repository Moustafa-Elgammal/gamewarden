import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { ApiError } from './api';
import { Icon, type IconName } from './icons';

/** Loads data once, again on reload(), and every so many seconds while the page is visible. */
export function useLoad<T>(load: () => Promise<T>, every = 0) {
  const [data, setData] = useState<T>();
  const [error, setError] = useState('');
  const fn = useRef(load);
  const reload = useCallback(async () => {
    try {
      setData(await fn.current());
      setError('');
    } catch (e) {
      if (e instanceof ApiError && e.code === 'signed_out') location.reload();
      setError((e as Error).message);
    }
  }, []);
  useEffect(() => {
    void reload();
    if (!every) return;
    const timer = setInterval(() => { if (!document.hidden) void reload(); }, every * 1000);
    return () => clearInterval(timer);
  }, [reload, every]);
  return { data, error, reload };
}

/** The time, which moves while the page is open. */
export function useNow(every = 30) {
  const [now, setNow] = useState(() => new Date());
  useEffect(() => {
    const timer = setInterval(() => setNow(new Date()), every * 1000);
    return () => clearInterval(timer);
  }, [every]);
  return now;
}

export function Problem({ text }: { text: string }) {
  return text ? <p className="problem" role="alert">{text}</p> : null;
}

/** ok: it works or was allowed. warn: the gateway said no, or look at this. bad: stopped or failed. */
export type Tone = 'ok' | 'warn' | 'bad' | 'info' | 'plain';

/** A state in one or two words. The color never says something that the words do not. */
export function Badge({ tone = 'plain', icon, children }: { tone?: Tone; icon?: IconName; children: ReactNode }) {
  return <span className={'badge ' + tone}>{icon && <Icon name={icon} />}{children}</span>;
}

export function Empty({ icon, children }: { icon: IconName; children: ReactNode }) {
  return <div className="empty"><Icon name={icon} /><p>{children}</p></div>;
}

/** Holds the place of a list while it loads, so that nothing jumps. */
export function Loading({ rows = 3 }: { rows?: number }) {
  return <div className="loading" aria-hidden="true">{Array.from({ length: rows }, (_, i) => <div key={i} />)}</div>;
}

interface Counted { ok: number; denied: number; error: number }
const total = (c: Counted) => c.ok + c.denied + c.error;
/** The longest bar of a list. Give it to each Calls, so that the bars can be compared. */
export const most = (list: Counted[]) => Math.max(0, ...list.map(total));

/** Calls as a bar, with the same numbers in words next to it. */
export function Calls({ ok, denied, error, of }: Counted & { of: number }) {
  const all = total({ ok, denied, error });
  if (!all) return <span className="muted">No calls</span>;
  const parts = ([['ok', ok, 'successful'], ['warn', denied, 'refused'], ['bad', error, 'failed']] as const).filter(([, n]) => n > 0);
  return (
    <div className="calls">
      <div className="track" aria-hidden="true" style={{ width: `${Math.max(4, (100 * all) / of)}%` }}>{parts.map(([tone, n]) => <i key={tone} className={tone} style={{ flexGrow: n }} />)}</div>
      <span>{parts.map(([tone, n, name], i) => <span key={tone} className={tone === 'bad' ? 'failed' : undefined}>{i > 0 && ', '}{count(n)} {name}</span>)}</span>
    </div>
  );
}

let show: (text: string) => void = () => {};
/** Says that something worked. What went wrong belongs next to the button, in a Problem. */
export const notify = (text: string) => show(text);

export function Toast() {
  const [text, setText] = useState('');
  const timer = useRef(0);
  useEffect(() => {
    show = (t) => {
      setText(t);
      clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setText(''), 6000);
    };
    return () => { show = () => {}; };
  }, []);
  return <div className="toast" role="status">{text && <p><Icon name="check" />{text}</p>}</div>;
}

export function Field(p: { label: string; value: string; set: (v: string) => void; hint?: string; step?: number; type?: string; auto?: string; required?: boolean; disabled?: boolean }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{p.label}</label>
      <input id={id} type={p.type ?? 'text'} value={p.value} required={p.required} disabled={p.disabled} step={p.step}
        autoComplete={p.auto ?? (p.type === 'password' ? 'new-password' : 'off')} spellCheck={false}
        aria-describedby={p.hint ? id + 'h' : undefined} onChange={(e) => p.set(e.target.value)} />
      {p.hint && <small id={id + 'h'}>{p.hint}</small>}
    </div>
  );
}

/**
 * A modal form. The browser's own dialog keeps the focus inside and closes on Escape. With unsaved it says that
 * instead, because Escape is pressed by accident. Cancel always closes.
 */
export function Dialog(p: { title: string; submit: string; danger?: boolean; wide?: boolean; unsaved?: string; close: () => void; run: () => Promise<void>; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    const before = document.activeElement;
    ref.current?.showModal();
    // A browser gives the focus back only when a dialog is closed, not when it is taken off the page.
    return () => { if (document.activeElement === document.body && before instanceof HTMLElement && before.isConnected) before.focus(); };
  }, []);
  // A long form hides its end, and an error that nobody sees looks like a button that does nothing.
  useEffect(() => { if (error) ref.current?.querySelector('.problem')?.scrollIntoView({ block: 'nearest' }); }, [error]);
  const run = async () => {
    setBusy(true);
    try {
      await p.run();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <dialog ref={ref} className={p.wide ? 'large' : undefined} aria-labelledby={title}
      // A browser lets a page refuse to close only once in a row. So the key is refused too, and a dialog that closed
      // all the same, as with the back button of a phone, opens again with the text in it.
      onKeyDown={(e) => { if (e.key === 'Escape' && p.unsaved) { e.preventDefault(); setError(p.unsaved); } }}
      onCancel={(e) => { if (p.unsaved && e.target === e.currentTarget) { e.preventDefault(); setError(p.unsaved); } }}
      onClose={() => { if (p.unsaved) { ref.current?.showModal(); setError(p.unsaved); } else p.close(); }}>
      <form onSubmit={(e) => { e.preventDefault(); void run(); }}>
        <h2 id={title}>{p.title}</h2>
        {p.children}
        <Problem text={error} />
        <div className="actions foot">
          <button type="button" className="quiet" onClick={p.close}>Cancel</button>
          <button className={p.danger ? 'danger' : ''} disabled={busy}>{busy ? 'Working…' : p.submit}</button>
        </div>
      </form>
    </dialog>
  );
}

const numeric = new Set(['Players', 'In', 'Out', 'Difference', 'Total', 'Calls that count']);

/** A table that scrolls inside its own box when the screen is narrow. The columns in wide are hidden there. */
export function Table({ label, head, wide, children }: { label: string; head: string[]; wide?: string[]; children: ReactNode }) {
  return (
    <div className="scroll" tabIndex={0} role="region" aria-label={label}>
      <table>
        <thead><tr>{head.map((h) => <th key={h} scope="col" className={[numeric.has(h) && 'num', wide?.includes(h) && 'wide'].filter(Boolean).join(' ') || undefined}>{h}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

/**
 * A part that stays closed until somebody needs it. note says what is inside, so nobody has to open it to know. The
 * content is not on the page while it is closed, so what somebody types has to live outside of it.
 */
export function Fold({ title, note, children }: { title: string; note?: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <div className="fold">
      <button type="button" aria-expanded={open} aria-controls={open ? id : undefined} onClick={() => setOpen(!open)}>
        <Icon name="chevron" /><span>{title}</span>{note && <small>{note}</small>}
      </button>
      {open && <div id={id}>{children}</div>}
    </div>
  );
}

export function Select(p: { label: string; value: string; set: (v: string) => void; options: [string, string][]; disabled?: boolean }) {
  const id = useId();
  return (
    <div className="filter">
      <label htmlFor={id}>{p.label}</label>
      <select id={id} value={p.value} disabled={p.disabled} onChange={(e) => p.set(e.target.value)}>
        {p.options.map(([v, name]) => <option key={v} value={v}>{name}</option>)}
        {/* A newer gateway may have a value that this page does not know. Without this the first one would show. */}
        {!p.options.some(([v]) => v === p.value) && <option value={p.value}>{p.value}</option>}
      </select>
    </div>
  );
}

/** The address of a screen: #/games/ID/TAB?filters */
export function link(game: string, tab = '', query: Record<string, string> = {}) {
  const q = new URLSearchParams(Object.entries(query).filter(([, v]) => v)).toString();
  return `#/games/${game}${tab && '/' + tab}${q && '?' + q}`;
}

export function Area(p: { label: string; value: string; set: (v: string) => void; hint?: string; rows?: number; required?: boolean }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{p.label}</label>
      <textarea id={id} rows={p.rows ?? 3} value={p.value} required={p.required} aria-describedby={p.hint ? id + 'h' : undefined} onChange={(e) => p.set(e.target.value)} />
      {p.hint && <small id={id + 'h'}>{p.hint}</small>}
    </div>
  );
}

export function Check(p: { label: string; value: boolean; set: (v: boolean) => void }) {
  return <label className="check"><input type="checkbox" checked={p.value} onChange={(e) => p.set(e.target.checked)} /> {p.label}</label>;
}

/** Tells people with the same name apart. The log and the staff list show the same one. */
export const shortId = (id: string) => id.slice(0, 8);

/** A moment the way people say it: Today, 14:05. The seconds matter when calls are compared. */
export function when(t: string, seconds = false) {
  const d = new Date(t);
  const days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(d).setHours(0, 0, 0, 0)) / 864e5);
  const day = days === 0 ? 'Today' : days === 1 ? 'Yesterday' : d.toLocaleDateString(undefined, { dateStyle: 'medium' });
  return `${day}, ${d.toLocaleTimeString(undefined, { timeStyle: seconds ? 'medium' : 'short' })}`;
}
/** The same inside a sentence: today, 14:05. */
export const whenIn = (t: string) => when(t).replace(/^(Today|Yesterday)/, (d) => d.toLowerCase());
export const count = (n: number) => n.toLocaleString();
