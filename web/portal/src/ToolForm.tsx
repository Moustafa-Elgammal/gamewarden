import { useState } from 'react';
import type { Tool } from './api';
import { acts, formOf, forGame, input, season, toolOf, type Form, type Input } from './form';
import { Icon } from './icons';
import { mistakes, tiers } from './tool';
import { Area, Check, Dialog, Field, Fold, Select } from './ui';
import { unknownIn } from './unknown';
import { ForGame, GroupLimits, Seasons } from './Variants';

/** Edits one tool. The gateway checks the result when the draft is saved. groups are the ones that the manifest names. */
export function ToolForm({ tool, taken, groups, close, save }: { tool?: Tool; taken: string[]; groups: string[]; close: () => void; save: (t: Tool) => Promise<void> }) {
  const [form, setForm] = useState<Form>(() => formOf(tool));
  const set = (part: Partial<Form>) => setForm((f) => ({ ...f, ...part }));
  const change = (key: number, part: Partial<Input>) => set({ inputs: form.inputs.map((i) => (i.key === key ? { ...i, ...part } : i)) });
  const cap = (k: keyof Form['caps']) => ({ value: form.caps[k] ?? '', set: (v: string) => set({ caps: { ...form.caps, [k]: v } }) });
  const act = acts(form);
  // A tool that only looks has one limit, the pause, and rarely another one for a group or a season.
  const varies = act || form.groups.length > 0 || form.seasons.length > 0;
  const strange = tool ? unknownIn(tool) : [];

  const build = (): Tool => {
    if (taken.includes(form.name)) throw new Error('Another tool has this name.');
    const made = toolOf(form, tool);
    const wrong = mistakes(made);
    if (wrong.length) throw new Error(wrong.join(' '));
    return made;
  };

  return (
    <Dialog wide title={tool ? `Edit ${tool.name}` : 'Add a tool'} submit="Save to draft" close={close} run={async () => save(build())}>
      <Field label="Tool name" value={form.name} set={(name) => set({ name })} required hint="Lowercase letters, digits and underscores. Agents call it by this name." />
      <Area label="Description" value={form.description} set={(description) => set({ description })} required hint="The agent reads this to decide when to use the tool." />
      <h3 className="part">Risk and limits</h3>
      <div className="pair">
        <div className="field"><Select label="Risk" value={form.tier} set={(tier) => set({ tier })} options={Object.entries(tiers)} /></div>
        <Field label="Seconds between calls" {...cap('cooldown_seconds')} hint="Empty for no pause." />
        {act && <Field label="Calls a day" {...cap('per_day_calls')} hint="For each player. Empty for no limit." />}
      </div>
      {act && (
        <>
          <div className="pair">
            <Field label="Amount a day" {...cap('per_day_amount')} hint="For each player. Empty for no limit." />
            <Field label="Input that holds the amount" value={form.amountParam} set={(amountParam) => set({ amountParam })} hint="For example quantity." />
          </div>
          <Check label="The player confirms each call" value={form.confirm} set={(confirm) => set({ confirm })} />
        </>
      )}
      {act && <ForGame form={form} set={set} />}
      {varies && <GroupLimits form={form} named={groups} set={(g) => set({ groups: g })} />}
      {varies && <Seasons form={form} named={groups} set={(seasons) => set({ seasons })} add={() => set({ seasons: [...form.seasons, season()] })} />}
      {act && (
        <Fold title="Effect on the game’s economy" note={form.flow ? `${form.flow === 'in' ? 'Brings in' : form.flow === 'out' ? 'Takes out' : form.flow} ${form.unit}` : 'Not counted'}>
          <p className="muted">Counts what this tool brings into the game or takes out of it, for the Economy page. It limits nothing.</p>
          <div className="pair">
            <div className="field"><Select label="This tool" value={form.flow} set={(flow) => set({ flow })} options={[['', 'Is not counted'], ['in', 'Brings something in'], ['out', 'Takes something out']]} /></div>
            {form.flow && <Field label="What is counted" value={form.unit} set={(unit) => set({ unit })} hint="For example coins. Tools with the same word are added up together." />}
          </div>
          {form.flow && forGame(form) && <Field label="Number in the game’s answer" value={form.resultField} set={(resultField) => set({ resultField })} hint="The name of a whole number at the top of the answer, for example earned. Empty counts the input that holds the amount." />}
          {form.flow && !forGame(form) && <p className="muted">The input that holds the amount is counted. What the player’s own game client answers is not, because a player could change it.</p>}
        </Fold>
      )}
      <h3 className="part">Where a call goes</h3>
      <div className="pair">
        <div className="field"><Select label="Goes to" value={form.backend} set={(backend) => set({ backend })} options={[['http', 'The game’s server'], ['relay', 'The player’s game client']]} /></div>
        {form.backend !== 'relay' && <div className="field"><Select label="Method" value={form.method} set={(method) => set({ method })} options={['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => [m, m])} /></div>}
        {form.backend !== 'relay' && <Field label="Path" value={form.url} set={(url) => set({ url })} required hint="Starts with /. {name} is filled from that input." />}
      </div>
      <h3 className="part">Inputs</h3>
      {form.inputs.map((i, n) => (
        <fieldset key={i.key} className="param">
          <legend>{i.name || `Input ${n + 1}`}</legend>
          <div className="pair">
            <Field label="Input name" value={i.name} set={(v) => change(i.key, { name: v })} required />
            <div className="field"><Select label="Type" value={i.type} set={(v) => change(i.key, { type: v })} options={[['string', 'Text'], ['integer', 'Whole number'], ['number', 'Number'], ['boolean', 'Yes or no']]} /></div>
          </div>
          {(i.type === 'integer' || i.type === 'number') && (
            <div className="pair">
              <Field label="Smallest" value={i.min} set={(v) => change(i.key, { min: v })} />
              <Field label="Largest" value={i.max} set={(v) => change(i.key, { max: v })} />
            </div>
          )}
          {i.type === 'string' && <Area label="Allowed values" value={i.choices} set={(v) => change(i.key, { choices: v })} rows={2} hint="One on each line. Empty allows any text." />}
          <div className="row">
            <Check label="Optional" value={i.optional} set={(v) => change(i.key, { optional: v })} />
            <button type="button" className="quiet" aria-label={`Remove input ${i.name || n + 1}`} onClick={() => set({ inputs: form.inputs.filter((x) => x.key !== i.key) })}>Remove input</button>
          </div>
        </fieldset>
      ))}
      <button type="button" className="quiet" onClick={() => set({ inputs: [...form.inputs, input()] })}><Icon name="plus" />Add input</button>
      {strange.length > 0 && (
        <>
          <h3 className="part">Settings that this portal does not know</h3>
          <p className="muted">The gateway is newer than this portal. These settings stay as they are. Use “Edit as text” in the draft to change them.</p>
          <dl className="raw">{strange.map(([path, v]) => <div key={path}><dt><code>{path}</code></dt><dd><code>{v}</code></dd></div>)}</dl>
        </>
      )}
    </Dialog>
  );
}
