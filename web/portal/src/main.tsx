import { StrictMode, useEffect, useState } from 'react';
import { createRoot } from 'react-dom/client';
import { api, ApiError, type Session } from './api';
import { GamePage } from './Game';
import { Games } from './Games';
import { Log } from './Log';
import { Staff } from './Staff';
import './style.css';

const signInErrors: Record<string, string> = {
  no_access: 'You signed in, but you have no access to this portal. Ask an admin for an invite link.',
  invite_invalid: 'This invite link was used or has expired. Ask for a new one.',
  already_staff: 'You have an account already. Sign in without the invite link.',
  sign_in_failed: 'The sign-in did not finish. Try again.',
  sign_in_unavailable: 'The studio’s sign-in service does not answer. Try again in a moment.',
  temporarily_unavailable: 'The portal cannot reach its database. Try again in a moment.',
};

function SignIn({ error }: { error: string }) {
  return (
    <main className="signin">
      <h1>Studio portal</h1>
      <p>Manage the tools that AI agents can use in your games.</p>
      {error && <p className="problem" role="alert">{error}</p>}
      <a className="button" href="/login">Sign in with your studio account</a>
    </main>
  );
}

const pages = [
  { path: 'games', name: 'Games', needs: undefined },
  { path: 'staff', name: 'Staff', needs: 'staff.manage' },
  { path: 'log', name: 'Log', needs: 'log.view' },
] as const;

function Portal({ me }: { me: Session }) {
  const read = () => location.hash.replace(/^#\/?/, '') || 'games';
  const [path, setPath] = useState(read);
  const [error, setError] = useState('');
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
    <>
      <div className="bar">
        <strong>Studio portal</strong>
        <nav aria-label="Main">
          {open.map((p) => <a key={p.path} href={'#/' + p.path} aria-current={p === page ? 'page' : undefined}>{p.name}</a>)}
        </nav>
        <span className="me">{me.login}</span>
        <button className="quiet" onClick={() => void signOut()}>Sign out</button>
      </div>
      <main>
        {error && <p className="problem" role="alert">{error}</p>}
        {page.path === 'games' && game && <GamePage key={game} id={game} tab={tab} query={query} />}
        {page.path === 'games' && !game && <Games manage={me.permissions.includes('games.manage')} />}
        {page.path === 'staff' && <Staff />}
        {page.path === 'log' && <Log />}
      </main>
    </>
  );
}

function App() {
  const [me, setMe] = useState<Session | null>();
  const [error, setError] = useState('');
  useEffect(() => {
    const code = new URLSearchParams(location.search).get('error');
    if (code) {
      setError(signInErrors[code] ?? signInErrors.sign_in_failed!);
      history.replaceState(null, '', '/');
    }
    api<Session>('GET', '/session').then(setMe, (e: ApiError) => {
      if (e.code !== 'signed_out') setError(e.message);
      setMe(null);
    });
  }, []);
  if (me === undefined) return null;
  return me ? <Portal me={me} /> : <SignIn error={error} />;
}

createRoot(document.getElementById('root')!).render(<StrictMode><App /></StrictMode>);
