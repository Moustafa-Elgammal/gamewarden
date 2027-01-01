// Seasons begin and end at a moment. Staff type it in their own zone, and every text has UTC next to it, because the
// days of the limits are UTC days, and colleagues may sit somewhere else.

const shape: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: 'short' };
const show = (d: Date, options: Intl.DateTimeFormatOptions) => d.toLocaleString(undefined, options);

export const zone = () => Intl.DateTimeFormat().resolvedOptions().timeZone;

/** 10 Jan 2027, 02:00 (00:00 UTC). The day stands there twice only when it is another one. */
export function moment(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  if (d.getMilliseconds()) return iso;
  const shape: Intl.DateTimeFormatOptions = { dateStyle: 'medium', timeStyle: d.getSeconds() ? 'medium' : 'short' }; // no part of it is left out
  if (d.getTimezoneOffset() === 0) return `${show(d, shape)} UTC`;
  const sameDay = show(d, { dateStyle: 'medium' }) === show(d, { dateStyle: 'medium', timeZone: 'UTC' });
  return `${show(d, shape)} (${show(d, { ...(sameDay ? { timeStyle: shape.timeStyle } : shape), timeZone: 'UTC' })} UTC)`;
}

/** 10 Jan 2027, 00:00 UTC, for next to a field that shows the time in this browser's zone. */
export const utc = (iso: string) => (Number.isNaN(Date.parse(iso)) ? iso : `${show(new Date(iso), { ...shape, timeZone: 'UTC' })} UTC`);

const two = (n: number) => String(n).padStart(2, '0');

/** What a field for date and time shows for a moment, in the zone of this browser. */
export function toField(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const day = `${String(d.getFullYear()).padStart(4, '0')}-${two(d.getMonth() + 1)}-${two(d.getDate())}`;
  return `${day}T${two(d.getHours())}:${two(d.getMinutes())}${d.getSeconds() ? ':' + two(d.getSeconds()) : ''}`;
}

/** The moment that somebody typed into such a field, in UTC. Empty while it is not complete. */
export function fromField(text: string): string {
  const d = new Date(text);
  return text && !Number.isNaN(d.getTime()) ? d.toISOString().replace('.000Z', 'Z') : '';
}
