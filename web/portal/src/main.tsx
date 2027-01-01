import { StrictMode, useEffect, useRef, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { api, ApiError, own, type Session } from './api';
import { ChangePassword, Enroll, LocalSignIn, type Ways } from './Account';
import { Boundary } from './Boundary';
import { GamePage } from './Game';
import { Games } from './Games';
import { Log } from './Log';
import { Icon } from './icons';
import { Staff } from './Staff';
import { Toast } from './ui';
import './style.css';

const signInErrors: Record<string, string> = {
  no_access: 'You signed in, but you have no access to this portal. Ask an admin for an invite link.',
  invite_invalid: 'This invite link was used or has expired. Ask for a new one.',
  already_staff: 'You have an account already. Sign in without the invite link.',
  sign_in_failed: 'The sign-in did not finish. Try again.',
  sign_in_unavailable: 'The studio’s sign-in service does not answer. Try again in a moment.',
  temporarily_unavailable: 'The portal cannot reach its database. Try again in a moment.',
};

function SignIn({ error, ways }: { error: string; ways: Ways }) {
  return (
    <main className="signin">
      <img className="mark" src="/icon.svg" alt="" />
      <h1>Studio portal</h1>
      <p>Manage the tools that AI agents can use in your games.</p>
      {error && <p className="problem" role="alert">{error}</p>}
      {ways.sso && <a className="button" href="/login">Sign in with your studio account</a>}
      {ways.sso && ways.local && <p>Or with a password:</p>}
      {ways.local && <LocalSignIn done={() => location.replace('/')} />}
    </main>
  );
}

const pages = [
  { path: 'games', name: 'Games', icon: 'games', needs: undefined },
  { path: 'staff', name: 'Staff', icon: 'staff', needs: 'staff.manage' },
  { path: 'log', name: 'Log', icon: 'log', needs: 'log.view' },
] as const;

function Portal({ me }: { me: Session }) {
  const read = () => location.hash.replace(/^#\/?/, '') || 'games';
  const [path, setPath] = useState(read);
  const [error, setError] = useState('');
  const [password, setPassword] = useState<'open' | 'done'>();
  const main = useRef<HTMLElement>(null);
  useEffect(() => {
    const go = () => setPath(read());
    addEventListener('hashchange', go);
    return () => removeEventListener('hashchange', go);
  }, []);
  const open = pages.filter((p) => !p.needs || me.permissions.includes(p.needs));
  const [route = '', query = ''] = path.split('?', 2);
  const [section, game, tab = ''] = route.split('/');
  const page = open.find((p) => p.path === section) ?? pages[0];
  useEffect(() => { if (!game) document.title = `${page.name}, Studio portal`; }, [page, game]);
  const signOut = () => api('POST', '/logout').then(() => location.assign('/'), (e: Error) => setError(e.message));
  return (
    <div className="app">
      <button className="skip" onClick={() => main.current?.focus()}>Skip to the content</button>
      <header className="side">
        <div className="brand"><img src="/icon.svg" alt="" /><strong>Studio portal</strong></div>
        <nav aria-label="Main">
          {open.map((p) => <a key={p.path} href={'#/' + p.path} aria-current={p === page ? 'page' : undefined}><Icon name={p.icon} />{p.name}</a>)}
        </nav>
        <div className="account">
          <span className="me">{me.login}</span>
          {me.local && <button className="quiet" onClick={() => setPassword('open')}>Password</button>}
          <button className="quiet" onClick={() => void signOut()}>Sign out</button>
        </div>
      </header>
      <main ref={main} tabIndex={-1}>
        {error && <p className="problem" role="alert">{error}</p>}
        {password === 'done' && <p className="notice" role="status">Your password is changed.</p>}
        {password === 'open' && <ChangePassword close={() => setPassword(undefined)} saved={() => setPassword('done')} />}
        <Boundary what="This page" at={path}>
          {page.path === 'games' && game && <GamePage key={game} id={game} tab={tab} query={query} />}
          {page.path === 'games' && !game && <Games manage={me.permissions.includes('games.manage')} />}
          {page.path === 'staff' && <Staff />}
          {page.path === 'log' && <Log />}
        </Boundary>
      </main>
      <Toast />
    </div>
  );
}

/** The code in an invite or reset link: #/join/CODE or #/reset/CODE. */
const enrollment = () => /^#\/(join|reset)\/([^/?]+)$/.exec(location.hash);

function App() {
  const [me, setMe] = useState<Session | null>();
  const [ways, setWays] = useState<Ways>();
  const [error, setError] = useState('');
  const [enroll] = useState(enrollment);
  useEffect(() => {
    const code = new URLSearchParams(location.search).get('error');
    if (code) {
      setError(own(signInErrors, code) ?? signInErrors.sign_in_failed!);
      history.replaceState(null, '', '/');
    }
    // A link opened in a tab that shows the portal already changes only the part after the #.
    const go = () => { if (enrollment()) location.reload(); };
    addEventListener('hashchange', go);
    api<Ways>('GET', '/signin').then(setWays, (e: Error) => { setError(e.message); setWays({ sso: false, local: false }); });
    if (!enroll) {
      api<Session>('GET', '/session').then(setMe, (e: ApiError) => {
        if (e.code !== 'signed_out') setError(e.message);
        setMe(null);
      });
    }
    return () => removeEventListener('hashchange', go);
  }, [enroll]);
  if (enroll && ways) return <Enroll kind={enroll[1] as 'join' | 'reset'} code={decodeURIComponent(enroll[2]!)} ways={ways} />;
  if (me) return <Portal me={me} />;
  return me === null && ways ? <SignIn error={error} ways={ways} /> : null;
}

createRoot(document.getElementById('root')!).render(<StrictMode><Boundary what="The portal"><App /></Boundary></StrictMode>);
