import { useId, useState } from 'react';
import { api, type Change, type Game, type Live, type Manifest, type Tool, type Version } from './api';
import { Boundary } from './Boundary';
import { Preview } from './Preview';
import { GroupForm, GroupList } from './Groups';
import { strictGroups } from './caps';
import { TextEditor } from './TextEditor';
import { ToolForm } from './ToolForm';
import { Icon } from './icons';
import { compare, exact, mistakes } from './tool';
import { ToolInfo } from './ToolInfo';
import { Badge, Dialog, Empty, Field, link, Loading, notify, Problem, Table, useLoad, when, whenIn, type Tone } from './ui';

const states = { draft: 'Draft', published: 'Published', discarded: 'Discarded' };
const tones: Record<Change['state'], Tone> = { draft: 'info', published: 'ok', discarded: 'plain' };
const kinds: Record<string, Tone> = { New: 'ok', Removed: 'bad', Changed: 'info' };
const body = (c: { title: string; base: number; rev?: number }, m: Manifest) => ({ title: c.title, base: c.base, rev: c.rev ?? 0, document: JSON.stringify(m) });

function Differences({ before, after, none }: { before: Manifest; after: Manifest; none: string }) {
  const all = compare(before, after);
  if (!all.length) return <Empty icon="check">{none}</Empty>;
  return all.map((d) => (
    <div key={d.tool} className="diff">
      <h3>{d.tool} <Badge tone={kinds[d.kind]}>{d.kind}</Badge></h3>
      {d.lines.length > 0 && (
        <dl>
          {d.lines.map((l) => (
            <div key={l.name} style={{ display: 'contents' }}>
              <dt>{l.name}</dt>
              <dd>{l.before !== undefined && <del aria-label={`before: ${l.before}`}>{l.before}</del>}{l.before !== undefined && <Icon name="arrow" />}
                <ins aria-label={`after: ${l.after ?? 'not set'}`}>{l.after ?? 'Not set'}</ins></dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  ));
}

/** The Changes tab: drafts, and every version the gateway holds. */
export function Changes({ game }: { game: Game }) {
  const id = game.id;
  const can = (p: 'tool.draft' | 'tool.publish') => game.permissions.includes(p);
  const changes = useLoad(() => api<{ changes: Change[] }>('GET', `/games/${id}/changes`), 30);
  const versions = useLoad(() => api<{ versions: Version[] }>('GET', `/games/${id}/read/versions`), 30);
  const [open, setOpen] = useState<'new' | 'file'>();
  const [back, setBack] = useState<Version>();
  const [all, setAll] = useState(false);
  const drafts = changes.data?.changes.filter((c) => c.state === 'draft') ?? [];
  const old = changes.data?.changes.filter((c) => c.state !== 'draft') ?? [];
  const list = versions.data?.versions ?? [];
  return (
    <>
      <p className="muted lead">The manifest is the list of tools that agents can use in this game, with their limits. You change it in a draft. Agents see the change when somebody publishes the draft as a new version.</p>
      <section>
        <div className="title">
          <h2>Drafts</h2>
          {can('tool.draft') && <div className="row"><button onClick={() => setOpen('new')}><Icon name="plus" />New draft</button><button className="quiet" onClick={() => setOpen('file')}><Icon name="upload" />Upload a file</button></div>}
        </div>
        <Problem text={changes.error} />
        {!changes.data && !changes.error && <Loading rows={1} />}
        {changes.data && !drafts.length && <Empty icon="changes">No drafts. A draft changes nothing in the game until somebody publishes it.</Empty>}
        {drafts.length > 0 && <ChangeTable label="Drafts" id={id} rows={drafts} />}
        {old.length > 0 && <p><button className="quiet" aria-expanded={all} onClick={() => setAll(!all)}>{all ? 'Hide' : 'Show'} published and discarded drafts</button></p>}
        {all && old.length > 0 && <ChangeTable label="Published and discarded drafts" id={id} rows={old} />}
      </section>
      <section>
        <h2>Versions</h2>
        <Problem text={versions.error} />
        {!versions.data && !versions.error && <Loading />}
        {list.length > 0 && (
          <Table label="Versions" wide={['By', 'Tools']} head={['Version', 'Published', 'By', 'Tools', ...(can('tool.publish') ? ['Change'] : [])]}>
            {list.map((v) => (
              <tr key={v.id}>
                <th scope="row" className="nowrap"><a href={link(id, 'version', { id: String(v.id) })}>Version {v.id}</a>{v.active && <> <Badge tone="ok" icon="check">Live</Badge></>}</th>
                <td>{when(v.created_at)}</td><td className="wide">{v.actor}</td><td className="wide">{v.tools}</td>
                {can('tool.publish') && <td>{!v.active && <button className="quiet" aria-label={`Roll back to version ${v.id}`} onClick={() => setBack(v)}>Roll back</button>}</td>}
              </tr>
            ))}
          </Table>
        )}
      </section>
      {open && <NewDraft id={id} file={open === 'file'} close={() => setOpen(undefined)} />}
      {back && <RollBack id={id} version={back.id} close={() => setBack(undefined)} done={() => { setBack(undefined); void versions.reload(); }} />}
    </>
  );
}

function ChangeTable({ label, id, rows }: { label: string; id: string; rows: Change[] }) {
  return (
    <Table label={label} head={['Title', 'State', 'By', 'Last change']} wide={['By', 'Last change']}>
      {rows.map((c) => (
        <tr key={c.id}>
          <th scope="row"><a href={link(id, 'draft', { id: c.id })}>{c.title}</a></th>
          <td><Badge tone={tones[c.state]}>{states[c.state]}{c.version ? ` as version ${c.version}` : ''}</Badge></td><td className="wide">{c.author}</td>
          <td className="wide">{when(c.updated_at)}{c.updated_by !== c.author && <><br /><small>{c.updated_by}</small></>}</td>
        </tr>
      ))}
    </Table>
  );
}

function RollBack({ id, version, close, done }: { id: string; version: number; close: () => void; done: () => void }) {
  return (
    <Dialog title={`Roll back to version ${version}?`} submit="Roll back" danger close={close}
      run={async () => { await api('POST', `/games/${id}/versions/${version}/activate`); done(); notify(`Version ${version} is live again.`); }}>
      <p>Agents get the tools of version {version} within seconds. The version that is live now stays in the list, so you can go back to it. Stopped tools stay stopped.</p>
    </Dialog>
  );
}

function NewDraft({ id, file, close }: { id: string; file: boolean; close: () => void }) {
  const [title, setTitle] = useState('');
  const [picked, setPicked] = useState<File>();
  const input = useId();
  const run = async () => {
    const live = await api<Live>('GET', `/games/${id}/read/tools`);
    let made: Change;
    if (file) {
      if (!picked) throw new Error('Choose a file first.');
      const format = /\.ya?ml$/i.test(picked.name) ? 'yaml' : 'json';
      made = await api<Change>('POST', `/games/${id}/changes`, { title, base: live.version.id, format, document: await picked.text() });
    } else {
      if (!exact(live.manifest)) throw new Error('A tool has a number too large to edit here. Upload a file instead.');
      made = await api<Change>('POST', `/games/${id}/changes`, body({ title, base: live.version.id }, live.manifest));
    }
    location.hash = link(id, 'draft', { id: made.id });
  };
  return (
    <Dialog title={file ? 'Upload a manifest' : 'New draft'} submit="Make draft" close={close} run={run}>
      <p>{file ? 'The file replaces the whole list of tools. You see every difference before you publish.' : 'It starts as a copy of the tools that are live now.'}</p>
      <Field label="What changes?" value={title} set={setTitle} required hint="For example: lower the daily sell limit" />
      {file && (
        <div className="field">
          <label htmlFor={input}>Tools file</label>
          <input id={input} type="file" accept=".json,.yaml,.yml" required onChange={(e) => setPicked(e.target.files?.[0])} />
          <small>A manifest in JSON or YAML.</small>
        </div>
      )}
    </Dialog>
  );
}

export function DraftPage({ game, id }: { game: Game; id: string }) {
  const at = `/games/${game.id}/changes/${encodeURIComponent(id)}`;
  const { data, error, reload } = useLoad(async () => {
    const change = await api<Change>('GET', at);
    // What it is compared with: the live tools, or for a finished draft the version it started from.
    const other = await api<Live>('GET', change.state === 'draft' ? `/games/${game.id}/read/tools` : `/games/${game.id}/versions/${change.base}`);
    return { change, other };
  });
  const [edit, setEdit] = useState<Tool | 'new'>();
  const [remove, setRemove] = useState<Tool>();
  const [groups, setGroups] = useState(false);
  const [asText, setAsText] = useState(false);
  const [ask, setAsk] = useState<'publish' | 'discard'>();
  const [problem, setProblem] = useState('');
  if (!data) return error ? <Problem text={error} /> : <Loading />;
  const { change, other } = data;
  const manifest = change.manifest!;
  const open = change.state === 'draft';
  const moved = open && other.version.id !== change.base;
  const canEdit = open && game.permissions.includes('tool.draft');
  const safe = exact(manifest);
  const wrong = open ? manifest.tools.filter((t) => mistakes(t).length > 0) : [];
  const strict = open ? manifest.tools.flatMap((t) => [...new Set(strictGroups(t).map((s) => s.group))].map((g) => `${t.name}, ${g}`)) : [];
  const same = compare(other.manifest, manifest).length === 0;

  // The page has the saved draft before the form closes. The other way round, parts of it would be replaced under
  // the hands of somebody who already goes on.
  const save = async (part: Partial<Manifest>, base = change.base) => {
    await api('PUT', at, body({ ...change, base }, { ...manifest, ...part }));
    await reload();
    setGroups(false);
    setEdit(undefined);
    setRemove(undefined);
  };
  const saveText = async (document: string, format: 'json' | 'yaml') => {
    await api('PUT', at, { title: change.title, base: change.base, rev: change.rev, document, format });
    await reload();
    setAsText(false);
  };
  const compared = () => save({}, other.version.id).then(() => setProblem(''), (e: Error) => setProblem(e.message));

  return (
    <>
      <a className="back" href={link(game.id, 'changes')}><Icon name="arrow" />All drafts and versions</a>
      <header className="title">
        <div><div className="row"><h2 className="page">{change.title}</h2><Badge tone={tones[change.state]}>{states[change.state]}{change.version ? ` as version ${change.version}` : ''}</Badge></div><p className="muted">Made by {change.author}. Last change {whenIn(change.updated_at)}{change.updated_by !== change.author && ` by ${change.updated_by}`}</p></div>
        {open && (
          <div className="row">
            {canEdit && <button className="quiet" onClick={() => setAsk('discard')}>Discard</button>}
            {change.publish === 'yes' && <button disabled={moved || same} onClick={() => setAsk('publish')}>Publish</button>}
          </div>
        )}
      </header>
      <Problem text={error || problem} />
      {open && change.publish === 'second_person' && <p className="notice">You edited this draft, so somebody else has to publish it. This game needs a second person.</p>}
      {open && change.publish === 'forbidden' && <p className="notice">Your role cannot publish. An admin or a tech manager can, from this page.</p>}
      {wrong.length > 0 && (
        <div className="notice">
          <p>These tools need a correction before this draft can be published. The gateway has rules that are newer than the tools.</p>
          <ul>{wrong.map((t) => <li key={t.name}>{t.name}: {mistakes(t).join(' ')}</li>)}</ul>
        </div>
      )}
      {strict.length > 0 && (
        <div className="notice look">
          <p><strong>A group may do less than everybody else.</strong> A player whose group the gateway was not told has the usual limits, so give everybody the strict limit and raise it for a group.</p>
          <ul>{strict.map((s) => <li key={s}>{s}</li>)}</ul>
        </div>
      )}
      {moved && (
        <div className="problem" role="alert">
          <p>Version {other.version.id} is live now. This draft was made from version {change.base}. The comparison below is with version {other.version.id}, so it also shows what publishing would undo.</p>
          {canEdit && safe && <button className="quiet" onClick={() => void compared()}>I checked it, continue from version {other.version.id}</button>}
        </div>
      )}
      <section>
        <h2>{open ? `Compared with the live version ${other.version.id}` : `Compared with version ${other.version.id}`}</h2>
        <Differences before={other.manifest} after={manifest} none="No difference." />
      </section>
      {open && (
        <Boundary what="The check of past calls" at={`${change.rev} ${other.version.id}`}>
          <Preview key={`${change.rev} ${other.version.id}`} at={at} rev={change.rev} live={other.version.id} />
        </Boundary>
      )}
      {open && (
        <section>
          <div className="title"><h2>Tools in this draft</h2>{canEdit && safe && <div className="row"><button className="quiet" onClick={() => setEdit('new')}><Icon name="plus" />Add tool</button><button className="quiet" onClick={() => setAsText(true)}><Icon name="text" />Edit as text</button></div>}</div>
          {!safe && <p className="notice">A tool has a number too large to edit here. Upload a file instead.</p>}
          <Table label="Tools in this draft" head={['Tool', ...(canEdit && safe ? ['Change'] : [])]}>
            {manifest.tools.map((t) => (
              <tr key={t.name}>
                <th scope="row"><ToolInfo t={t}>{t.name}</ToolInfo></th>
                {canEdit && safe && (
                  <td><div className="row">
                    <button className="quiet" aria-label={`Edit ${t.name}`} onClick={() => setEdit(t)}>Edit</button>
                    {manifest.tools.length > 1 && <button className="quiet" aria-label={`Remove ${t.name}`} onClick={() => setRemove(t)}>Remove</button>}
                  </div></td>
                )}
              </tr>
            ))}
          </Table>
        </section>
      )}
      {open && (manifest.groups?.length || (canEdit && safe)) && <GroupList manifest={manifest} edit={canEdit && safe ? () => setGroups(true) : undefined} />}
      {groups && <GroupForm manifest={manifest} close={() => setGroups(false)} save={(names) => save({ groups: names })} />}
      {edit && (
        <ToolForm tool={edit === 'new' ? undefined : edit} taken={manifest.tools.filter((t) => t !== edit).map((t) => t.name)} groups={manifest.groups ?? []} close={() => setEdit(undefined)}
          save={(t) => save({ tools: edit === 'new' ? [...manifest.tools, t] : manifest.tools.map((x) => (x === edit ? t : x)) })} />
      )}
      {asText && <TextEditor manifest={manifest} close={() => setAsText(false)} save={saveText} />}
      {remove && (
        <Dialog title={`Remove ${remove.name} from the draft?`} submit="Remove" danger close={() => setRemove(undefined)} run={() => save({ tools: manifest.tools.filter((t) => t !== remove) })}>
          <p>Agents lose the tool when the draft is published. You can roll back afterwards.</p>
        </Dialog>
      )}
      {ask === 'publish' && (
        <Dialog title="Publish these tools?" submit="Publish" close={() => setAsk(undefined)}
          run={async () => { await api('POST', at + '/publish', { rev: change.rev }); location.hash = link(game.id, 'changes'); notify('Published. Agents get the new tools within seconds.'); }}>
          <p>These differences go live for all players of {game.name} within seconds. You can roll back to version {other.version.id} at any time.</p>
          <ul>{compare(other.manifest, manifest).map((d) => <li key={d.tool}>{d.tool}: {d.kind.toLowerCase()}</li>)}</ul>
        </Dialog>
      )}
      {ask === 'discard' && (
        <Dialog title="Discard this draft?" submit="Discard" danger close={() => setAsk(undefined)} run={async () => { await api('DELETE', at); location.hash = link(game.id, 'changes'); notify('The draft is discarded.'); }}>
          <p>Nobody can edit or publish it any more. The live tools do not change.</p>
        </Dialog>
      )}
    </>
  );
}

/** One version, compared with the live one, with a download and a way back to it. */
export function VersionPage({ game, id }: { game: Game; id: string }) {
  const { data, error, reload } = useLoad(async () => {
    const [mine, live] = await Promise.all([
      api<Live>('GET', `/games/${game.id}/versions/${encodeURIComponent(id)}`), api<Live>('GET', `/games/${game.id}/read/tools`)]);
    return { mine, live };
  });
  const [back, setBack] = useState(false);
  if (!data) return error ? <Problem text={error} /> : <Loading />;
  const { mine, live } = data;
  const active = mine.version.id === live.version.id;
  return (
    <>
      <a className="back" href={link(game.id, 'changes')}><Icon name="arrow" />All drafts and versions</a>
      <header className="title">
        <div><h2 className="page">Version {mine.version.id}{active && <> <Badge tone="ok" icon="check">Live</Badge></>}</h2><p className="muted">Published by {mine.version.actor}, {whenIn(mine.version.created_at)}</p></div>
        <div className="row">
          <a className="button quiet" href={`/api/games/${game.id}/versions/${mine.version.id}/file`} download><Icon name="download" />Download</a>
          {!active && game.permissions.includes('tool.publish') && <button onClick={() => setBack(true)}>Roll back to this version</button>}
        </div>
      </header>
      <Problem text={error} />
      {active ? (
        <Table label="Tools" head={['Tool']}>
          {mine.manifest.tools.map((t) => <tr key={t.name}><th scope="row"><ToolInfo t={t}>{t.name}</ToolInfo></th></tr>)}
        </Table>
      ) : (
        <section>
          <h2>What a rollback changes</h2>
          <Differences before={live.manifest} after={mine.manifest} none={`The same tools as the live version ${live.version.id}.`} />
        </section>
      )}
      {back && <RollBack id={game.id} version={mine.version.id} close={() => setBack(false)} done={() => { setBack(false); void reload(); }} />}
    </>
  );
}
