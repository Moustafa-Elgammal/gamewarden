import { useEffect, useState, type FormEvent, type ReactNode } from 'react';
import { api, ApiError } from './api';
import { qr } from './qr';
import { Dialog, Field, Problem } from './ui';

export interface Ways { sso: boolean; local: boolean }

const passwordHint = 'At least 12 characters. A few random words are easy to remember.';

function Form({ submit, run, children }: { submit: string; run: () => Promise<void>; children: ReactNode }) {
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const go = async (e: FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      await run();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <form onSubmit={(e) => void go(e)}>
      {children}
      <Problem text={error} />
      <button disabled={busy}>{busy ? 'Working…' : submit}</button>
    </form>
  );
}

export function LocalSignIn({ done }: { done: () => void }) {
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [totp, setTotp] = useState('');
  const run = async () => {
    try {
      await api('POST', '/local/login', { email, password, totp });
    } catch (e) {
      setTotp(''); // a code works once
      throw e;
    }
    done();
  };
  return (
    <Form submit="Sign in" run={run}>
      <Field label="Email" type="email" auto="username" value={email} set={setEmail} required />
      <Field label="Password" type="password" auto="current-password" value={password} set={setPassword} required />
      <Field label="Code" auto="one-time-code" value={totp} set={setTotp} required hint="From your authenticator app, or one of your recovery codes." />
      <p className="muted">Lost your password or phone? Ask an admin for a reset link.</p>
    </Form>
  );
}

function Code({ text }: { text: string }) {
  const m = qr(text);
  if (!m) return null;
  const path = m.flatMap((row, y) => row.map((dark, x) => (dark ? `M${x + 4} ${y + 4}h1v1h-1z` : ''))).join('');
  return (
    <svg className="qr" role="img" aria-label="QR code for your authenticator app" viewBox={`0 0 ${m.length + 8} ${m.length + 8}`} shapeRendering="crispEdges">
      <rect width="100%" height="100%" fill="#fff" />
      <path d={path} fill="#000" />
    </svg>
  );
}

function Recovery({ codes }: { codes: string[] }) {
  const [copied, setCopied] = useState(false);
  return (
    <>
      <h1>Save your recovery codes</h1>
      <p>Each code signs you in once, together with your password, when you do not have your phone. They are not shown again.</p>
      <ul className="codes">{codes.map((c) => <li key={c}>{c}</li>)}</ul>
      <p role="status">{copied ? 'Copied.' : ''}</p>
      <div className="row">
        <button className="quiet" onClick={() => void navigator.clipboard.writeText(codes.join('\n')).then(() => setCopied(true))}>Copy</button>
        <button onClick={() => location.replace('/')}>I saved them</button>
      </div>
    </>
  );
}

/** Where an invite or a reset link leads: choose a password and connect an authenticator app. */
export function Enroll({ kind, code, ways }: { kind: 'join' | 'reset'; code: string; ways: Ways }) {
  const [setup, setSetup] = useState<{ email: string; secret: string; setup: string; issuer: string }>();
  const [error, setError] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [totp, setTotp] = useState('');
  const [recovery, setRecovery] = useState<string[]>();
  const begin = () => api<NonNullable<typeof setup>>('POST', '/local/setup', { code }).then(setSetup, (e: Error) => setError(e.message));
  // The code travels in the body of a request, so it is in no address that a server would log.
  const viaStudio = () => void api<{ url: string }>('POST', '/signin', { invite: code }).then((to) => location.replace(to.url), (e: Error) => setError(e.message));
  const onlyStudio = kind === 'join' && ways.sso && !ways.local;
  useEffect(() => {
    document.title = 'Your account, Studio portal';
    if (onlyStudio) viaStudio();
    else void begin();
  }, []);
  const run = async () => {
    try {
      setRecovery((await api<{ recovery: string[] }>('POST', '/local/' + kind, { code, email, password, setup: setup!.setup, totp })).recovery);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'setup_expired') {
        setTotp('');
        await begin();
      }
      throw e;
    }
  };
  if (recovery) return <main className="signin"><img className="mark" src="/icon.svg" alt="" /><Recovery codes={recovery} /></main>;
  const name = setup?.email || email.trim().toLowerCase() || 'account';
  return (
    <main className="signin">
      <img className="mark" src="/icon.svg" alt="" />
      <h1>{kind === 'join' ? 'Join the studio portal' : 'Set a new password'}</h1>
      {onlyStudio && !error && <p>Going to your studio’s sign-in page…</p>}
      {error ? <><Problem text={error} /><a href="/">Go to the sign-in page</a></> : setup && (
        <>
          {kind === 'join' && ways.sso && (
            <>
              <p><button onClick={viaStudio}>Join with your studio account</button></p>
              <p>Or make an account with a password:</p>
            </>
          )}
          <Form submit={kind === 'join' ? 'Create account' : 'Save'} run={run}>
            {setup.email ? <p>For {setup.email}. Your old password, app and recovery codes stop working.</p>
              : <Field label="Email" type="email" auto="username" value={email} set={setEmail} required />}
            <Field label="Password" type="password" auto="new-password" value={password} set={setPassword} required hint={passwordHint} />
            <h2>Connect your authenticator app</h2>
            <p>Scan this with an app such as Google Authenticator, 1Password or Aegis. It makes a new code every 30 seconds.</p>
            <Code text={`otpauth://totp/${encodeURIComponent(`${setup.issuer}:${name}`)}?secret=${setup.secret}&issuer=${encodeURIComponent(setup.issuer)}`} />
            <p>No camera? Enter this key: <code className="key">{setup.secret.match(/.{4}/g)!.join(' ')}</code></p>
            <Field label="Code from the app" auto="one-time-code" value={totp} set={setTotp} required />
          </Form>
        </>
      )}
    </main>
  );
}

export function ChangePassword({ close, saved }: { close: () => void; saved: () => void }) {
  const [password, setPassword] = useState('');
  const [totp, setTotp] = useState('');
  const [next, setNext] = useState('');
  return (
    <Dialog title="Change your password" submit="Change" close={close}
      run={async () => { await api('PUT', '/local/password', { password, totp, new: next }); saved(); }}>
      <Field label="Current password" type="password" auto="current-password" value={password} set={setPassword} required />
      <Field label="Code" auto="one-time-code" value={totp} set={setTotp} required hint="From your authenticator app, or a recovery code." />
      <Field label="New password" type="password" auto="new-password" value={next} set={setNext} required hint={passwordHint} />
      <p className="muted">You are signed out everywhere else.</p>
    </Dialog>
  );
}
