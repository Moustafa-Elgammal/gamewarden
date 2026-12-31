import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from 'react';
import { ApiError } from './api';

/** Loads data once and again on reload(). */
export function useLoad<T>(load: () => Promise<T>) {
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
  useEffect(() => void reload(), [reload]);
  return { data, error, reload };
}

export function Problem({ text }: { text: string }) {
  return text ? <p className="problem" role="alert">{text}</p> : null;
}

export function Field(p: { label: string; value: string; set: (v: string) => void; hint?: string; type?: string; required?: boolean; disabled?: boolean }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{p.label}</label>
      <input id={id} type={p.type ?? 'text'} value={p.value} required={p.required} disabled={p.disabled}
        autoComplete={p.type === 'password' ? 'new-password' : 'off'} spellCheck={false}
        aria-describedby={p.hint ? id + 'h' : undefined} onChange={(e) => p.set(e.target.value)} />
      {p.hint && <small id={id + 'h'}>{p.hint}</small>}
    </div>
  );
}

/** A modal form. The browser's own dialog keeps the focus inside and closes on Escape. */
export function Dialog(p: { title: string; submit: string; danger?: boolean; close: () => void; run: () => Promise<void>; children: ReactNode }) {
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
    <dialog ref={ref} aria-labelledby={title} onClose={p.close}>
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
