import { useState } from 'react';
import type { Param, Tool } from './api';
import { Icon } from './icons';
import { mistakes, tiers } from './tool';
import { Area, Check, Dialog, Field, Select } from './ui';

interface Input { key: number; name: string; type: string; optional: boolean; min: string; max: string; choices: string }

let keys = 0;
const input = (name = '', p: Param = { type: 'string' }): Input => ({
  key: ++keys, name, type: p.type, optional: !!p.optional, min: p.min?.toString() ?? '', max: p.max?.toString() ?? '', choices: p.enum?.join('\n') ?? '',
});

function whole(label: string, v: string): number | undefined {
  if (!v.trim()) return undefined;
  const n = Number(v);
  if (!Number.isSafeInteger(n)) throw new Error(`${label}: enter a whole number.`);
  return n;
}

/** Edits one tool. The gateway checks the result when the draft is saved. */
export function ToolForm({ tool, taken, close, save }: { tool?: Tool; taken: string[]; close: () => void; save: (t: Tool) => Promise<void> }) {
  const [name, setName] = useState(tool?.name ?? '');
  const [description, setDescription] = useState(tool?.description ?? '');
  const [tier, setTier] = useState(tool?.tier ?? 'read');
  const [confirm, setConfirm] = useState(!!tool?.confirm);
  const [backend, setBackend] = useState(tool?.backend || 'http');
  const [method, setMethod] = useState(tool?.http.method || 'GET');
  const [url, setUrl] = useState(tool?.http.url ?? '');
  const [cooldown, setCooldown] = useState(tool?.caps?.cooldown_seconds?.toString() ?? '');
  const [calls, setCalls] = useState(tool?.caps?.per_day_calls?.toString() ?? '');
  const [amount, setAmount] = useState(tool?.caps?.per_day_amount?.toString() ?? '');
  const [amountParam, setAmountParam] = useState(tool?.caps?.amount_param ?? '');
  const [inputs, setInputs] = useState(() => Object.entries(tool?.params ?? {}).map(([n, p]) => input(n, p)));
  const change = (key: number, part: Partial<Input>) => setInputs(inputs.map((i) => (i.key === key ? { ...i, ...part } : i)));
  const acts = tier !== 'read';

  const build = (): Tool => {
    if (taken.includes(name)) throw new Error('Another tool has this name.');
    const params: Record<string, Param> = {};
    for (const i of inputs) {
      if (!/^[a-z][a-z0-9_]*$/.test(i.name)) throw new Error('Each input needs a name of lowercase letters, digits and underscores.');
      if (i.name in params) throw new Error(`Two inputs are called ${i.name}.`);
      const number = i.type === 'integer' || i.type === 'number';
      const choices = i.type === 'string' ? i.choices.split('\n').map((c) => c.trim()).filter(Boolean) : [];
      params[i.name] = {
        type: i.type, optional: i.optional || undefined, enum: choices.length ? choices : undefined,
        min: number ? whole(`${i.name}, smallest`, i.min) : undefined, max: number ? whole(`${i.name}, largest`, i.max) : undefined,
      };
    }
    const perDay = acts ? whole('Amount a day', amount) : undefined;
    const made: Tool = {
      name, description, tier, confirm: (acts && confirm) || undefined, backend: backend === 'http' ? tool?.backend && 'http' : backend,
      caps: {
        cooldown_seconds: whole('Seconds between calls', cooldown), per_day_calls: acts ? whole('Calls a day', calls) : undefined,
        per_day_amount: perDay, amount_param: perDay ? amountParam : undefined,
      },
      http: backend === 'http' ? { method, url } : { method: '', url: '' },
      params: inputs.length ? params : undefined,
    };
    const wrong = mistakes(made);
    if (wrong.length) throw new Error(wrong.join(' '));
    return made;
  };

  return (
    <Dialog wide title={tool ? `Edit ${tool.name}` : 'Add a tool'} submit="Save to draft" close={close} run={async () => save(build())}>
      <Field label="Tool name" value={name} set={setName} required hint="Lowercase letters, digits and underscores. Agents call it by this name." />
      <Area label="Description" value={description} set={setDescription} required hint="The agent reads this to decide when to use the tool." />
      <h3 className="part">Risk and limits</h3>
      <div className="pair">
        <div className="field"><Select label="Risk" value={tier} set={setTier} options={Object.entries(tiers)} /></div>
        <Field label="Seconds between calls" value={cooldown} set={setCooldown} hint="Empty for no pause." />
        {acts && <Field label="Calls a day" value={calls} set={setCalls} hint="For each player. Empty for no limit." />}
      </div>
      {acts && (
        <>
          <div className="pair">
            <Field label="Amount a day" value={amount} set={setAmount} hint="For each player. Empty for no limit." />
            <Field label="Input that holds the amount" value={amountParam} set={setAmountParam} hint="For example quantity." />
          </div>
          <Check label="The player confirms each call" value={confirm} set={setConfirm} />
        </>
      )}
      <h3 className="part">Where a call goes</h3>
      <div className="pair">
        <div className="field"><Select label="Goes to" value={backend} set={setBackend} options={[['http', 'The game’s server'], ['relay', 'The player’s game client']]} /></div>
        {backend === 'http' && <div className="field"><Select label="Method" value={method} set={setMethod} options={['GET', 'POST', 'PUT', 'PATCH', 'DELETE'].map((m) => [m, m])} /></div>}
        {backend === 'http' && <Field label="Path" value={url} set={setUrl} required hint="Starts with /. {name} is filled from that input." />}
      </div>
      <h3 className="part">Inputs</h3>
      {inputs.map((i, n) => (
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
            <button type="button" className="quiet" aria-label={`Remove input ${i.name || n + 1}`} onClick={() => setInputs(inputs.filter((x) => x.key !== i.key))}>Remove input</button>
          </div>
        </fieldset>
      ))}
      <button type="button" className="quiet" onClick={() => setInputs([...inputs, input()])}><Icon name="plus" />Add input</button>
    </Dialog>
  );
}
