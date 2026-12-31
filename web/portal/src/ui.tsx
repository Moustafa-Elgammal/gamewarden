import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { ApiError } from './api';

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

export function Problem({ text }: { text: string }) {
  return text ? <p className="problem" role="alert">{text}</p> : null;
}

export function Field(p: { label: string; value: string; set: (v: string) => void; hint?: string; type?: string; auto?: string; required?: boolean; disabled?: boolean }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{p.label}</label>
      <input id={id} type={p.type ?? 'text'} value={p.value} required={p.required} disabled={p.disabled}
        autoComplete={p.auto ?? (p.type === 'password' ? 'new-password' : 'off')} spellCheck={false}
        aria-describedby={p.hint ? id + 'h' : undefined} onChange={(e) => p.set(e.target.value)} />
      {p.hint && <small id={id + 'h'}>{p.hint}</small>}
    </div>
  );
}

/** A modal form. The browser's own dialog keeps the focus inside and closes on Escape. */
export function Dialog(p: { title: string; submit: string; danger?: boolean; wide?: boolean; close: () => void; run: () => Promise<void>; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const title = useId();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => ref.current?.showModal(), []);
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
    <dialog ref={ref} className={p.wide ? 'large' : undefined} aria-labelledby={title} onClose={p.close}>
      <form onSubmit={(e) => { e.preventDefault(); void run(); }}>
        <h2 id={title}>{p.title}</h2>
        {p.children}
        <Problem text={error} />
        <div className="actions">
          <button type="button" className="quiet" onClick={p.close}>Cancel</button>
          <button className={p.danger ? 'danger' : ''} disabled={busy}>{busy ? 'Working…' : p.submit}</button>
        </div>
      </form>
    </dialog>
  );
}

const numeric = new Set(['Successful', 'Refused', 'Failed', 'Players']);

/** A table that scrolls inside its own box when the screen is narrow. The columns in wide are hidden there. */
export function Table({ label, head, wide, children }: { label: string; head: string[]; wide?: string[]; children: ReactNode }) {
  return (
    <div className="scroll" tabIndex={0} role="region" aria-label={label}>
      <table>
        <thead><tr>{head.map((h) => <th key={h} scope="col" className={numeric.has(h) ? 'num' : wide?.includes(h) ? 'wide' : undefined}>{h}</th>)}</tr></thead>
        <tbody>{children}</tbody>
      </table>
    </div>
  );
}

export function Select(p: { label: string; value: string; set: (v: string) => void; options: [string, string][] }) {
  const id = useId();
  return (
    <div className="filter">
      <label htmlFor={id}>{p.label}</label>
      <select id={id} value={p.value} onChange={(e) => p.set(e.target.value)}>
        {p.options.map(([v, name]) => <option key={v} value={v}>{name}</option>)}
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

export const when = (t: string) => new Date(t).toLocaleString();
export const count = (n: number) => n.toLocaleString();
