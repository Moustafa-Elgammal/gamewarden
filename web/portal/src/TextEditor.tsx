import { useId, useRef, useState } from 'react';
import type { Manifest } from './api';
import { Dialog, Select } from './ui';
import { toYaml } from './yaml';

type Format = 'yaml' | 'json';
// The groups come before the tools that use them.
const ordered = ({ version, game, groups, ...m }: Manifest) => ({ version, game, groups, ...m });
const write = (m: Manifest, format: Format) => (format === 'yaml' ? toYaml(ordered(m)) : JSON.stringify(ordered(m), null, 2) + '\n');

// The gateway takes 256 KiB of YAML and 1 MiB of JSON. Very large manifests open as what can be saved again.
const fits = (m: Manifest): Format => (new TextEncoder().encode(toYaml(m)).length < 200 * 1024 ? 'yaml' : 'json');

const lineOf = (text: string, at: number) => text.slice(0, at).split('\n').length;
const startOf = (text: string, line: number) => text.split('\n').slice(0, line - 1).reduce((n, l) => n + l.length + 1, 0);

/** Where a browser says that JSON breaks off. Each says it in its own words, and some do not say it. */
function place(message: string, text: string): number | undefined {
  const at = /position (\d+)/.exec(message);
  if (at) return Number(at[1]);
  const [, line, column] = /line (\d+) column (\d+)/.exec(message) ?? [];
  return line ? startOf(text, Number(line)) + Number(column) - 1 : undefined;
}

/**
 * The whole manifest of a draft as text, for somebody who changes much at once. It goes to the gateway as it was
 * typed, which checks it like a file, so this page needs no rules of its own.
 */
export function TextEditor({ manifest, close, save }: { manifest: Manifest; close: () => void; save: (text: string, format: Format) => Promise<void> }) {
  const [format, setFormat] = useState<Format>(() => fits(manifest));
  const [start, setStart] = useState(() => write(manifest, format));
  const [text, setText] = useState(start);
  const [line, setLine] = useState(1);
  const area = useRef<HTMLTextAreaElement>(null);
  const id = useId();
  const changed = text !== start;
  const change = (to: string) => {
    setFormat(to as Format);
    setStart(write(manifest, to as Format));
    setText(write(manifest, to as Format));
    setLine(1);
  };
  const show = (at: number, whole = false) => {
    area.current?.focus();
    const end = text.indexOf('\n', at);
    area.current?.setSelectionRange(at, whole ? (end < 0 ? text.length : end) : at + 1);
    setLine(lineOf(text, at));
  };
  const run = async () => {
    if (format === 'json') {
      try {
        JSON.parse(text);
      } catch (e) {
        const at = place((e as Error).message, text);
        if (at === undefined) throw new Error('This is not complete JSON. Look for a missing comma, quote or bracket.');
        show(at);
        throw new Error(`This is not complete JSON. Look at line ${lineOf(text, at)}, or the end of the line before it, for a missing comma, quote or bracket.`);
      }
    }
    try {
      await save(text, format);
    } catch (e) {
      const message = (e as Error).message;
      // Text that YAML would read as another value. The words of the gateway say what to do.
      const other = /(?:^|\s)- line (\d+): /.exec(message);
      if (other) show(startOf(text, Number(other[1])), true);
      // Where the gateway cannot read on, it gives line and column, and draws the lines around it.
      const [, l, c, what] = /decode yaml: \[(\d+):(\d+)\] ([^\n]+)/.exec(message) ?? [];
      if (!l) throw e;
      show(Math.min(startOf(text, Number(l)) + Number(c) - 1, text.length));
      throw new Error(`The gateway cannot read line ${l}: ${what}. Look at its indentation, its quotes, and the line before it.`);
    }
  };
  return (
    <Dialog wide title="Edit the manifest as text" submit="Save to draft" close={close} run={run}
      unsaved={changed ? 'Your text is not saved. Save it, or click Cancel to drop it.' : undefined}>
      <div className="field">
        <Select label="Format" value={format} set={change} options={[['yaml', 'YAML'], ['json', 'JSON']]} disabled={changed} />
        {changed && <small>Save your text before you change the format.</small>}
      </div>
      <div className="field">
        <label htmlFor={id}>Manifest</label>
        <textarea ref={area} id={id} className="code" rows={20} wrap="off" spellCheck={false} autoCapitalize="off" autoComplete="off" required
          value={text} aria-describedby={id + 'h'} onChange={(e) => setText(e.target.value)}
          onSelect={(e) => setLine(lineOf(text, e.currentTarget.selectionStart))} />
        <small id={id + 'h'}>Line {line}. The gateway keeps the content, not the comments and the layout.</small>
      </div>
      <p className="muted">Does your studio keep this manifest in a repository? Then change it there and upload the file, or the two will drift apart.</p>
    </Dialog>
  );
}
