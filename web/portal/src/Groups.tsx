import { useState } from 'react';
import type { Manifest } from './api';
import { Area, Dialog } from './ui';

/** The tools that have other limits for a group, now or in a season. */
const users = (m: Manifest, group: string) => m.tools.filter((t) => [t.caps_by_group, ...(t.seasons ?? []).map((s) => s.caps_by_group)].some((g) => g && Object.hasOwn(g, group))).map((t) => t.name);

/** The groups of players that a draft names, in a part of their own under the tools. */
export function GroupList({ manifest, edit }: { manifest: Manifest; edit?: () => void }) {
  const groups = manifest.groups ?? [];
  return (
    <section>
      <div className="title"><h2>Groups of players</h2>{edit && <button className="quiet" onClick={edit}>{groups.length ? 'Edit groups' : 'Add groups'}</button>}</div>
      {!groups.length && <p className="muted">None, so every player has the same limits. You need a group only if some players may do more, for example subscribers.</p>}
      {groups.length > 0 && (
        <>
          <ul className="by-group">{groups.map((g) => <li key={g}><strong>{g}:</strong> {users(manifest, g).length ? `other limits in ${users(manifest, g).join(', ')}` : 'no tool has other limits for it yet'}</li>)}</ul>
          <p className="muted">Your game’s server tells the gateway who is in a group. A player it said nothing about has the usual limits.</p>
        </>
      )}
    </section>
  );
}

export function GroupForm({ manifest, close, save }: { manifest: Manifest; close: () => void; save: (groups?: string[]) => Promise<void> }) {
  const [text, setText] = useState(manifest.groups?.join('\n') ?? '');
  const run = async () => {
    const groups = [...new Set(text.split('\n').map((g) => g.trim()).filter(Boolean))];
    for (const gone of manifest.groups?.filter((g) => !groups.includes(g)) ?? []) {
      const by = users(manifest, gone);
      if (by.length) throw new Error(`${by.join(', ')} still ${by.length === 1 ? 'has' : 'have'} other limits for ${gone}. Remove those limits first.`);
    }
    await save(groups.length ? groups : undefined);
  };
  return (
    <Dialog title="Groups of players" submit="Save to draft" close={close} run={run}>
      <p>A group can have other limits than everybody else. You set them in the form of a tool.</p>
      <Area label="Names of the groups" value={text} set={setText} rows={4} hint="One on each line, for example established and subscriber. Lowercase letters, digits and underscores. Your game’s server uses the same names." />
    </Dialog>
  );
}
