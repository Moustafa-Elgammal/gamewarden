import type { ReactNode } from 'react';

// Drawn for this portal on a 20 by 20 grid with one line width, so no icon package ships to the browser.
const paths = {
  games: <path d="M6.5 6h7A4.5 4.5 0 0 1 18 10.5v1a2.5 2.5 0 0 1-4.6 1.4L12.5 12h-5l-.9.9A2.5 2.5 0 0 1 2 11.5v-1A4.5 4.5 0 0 1 6.5 6ZM6.5 8v2.5M5.25 9.25h2.5M13.5 9.25h.01" />,
  staff: <path d="M7.5 9.5a3 3 0 1 0 0-6 3 3 0 0 0 0 6ZM2.5 16.5c0-2.8 2.2-4.5 5-4.5s5 1.7 5 4.5M13 4a2.8 2.8 0 0 1 0 5.3M14.8 12.3c1.7.6 2.7 2.1 2.7 4.2" />,
  log: <path d="M5 3h10v14H5zM8 7h4M8 10h4M8 13h2" />,
  overview: <path d="M3.5 14.5a7 7 0 1 1 13 0M10 11l3-3.5M3.5 14.5h13" />,
  tools: <path d="M12.5 3.3a4 4 0 0 0-4 5.4L3.3 13.9a1.7 1.7 0 0 0 2.8 2.8l5.2-5.2a4 4 0 0 0 5.4-4.9L14.2 9 11 8.9 11 5.8z" />,
  changes: <path d="M5.5 7a2 2 0 1 0 0-4 2 2 0 0 0 0 4Zm0 10a2 2 0 1 0 0-4 2 2 0 0 0 0 4Zm9-8a2 2 0 1 0 0-4 2 2 0 0 0 0 4ZM5.5 7v6M14.5 9c0 3-3 3.5-6 4" />,
  activity: <path d="M2.5 10.5h3.5l2.5-6 3.5 11 2.3-5h3.2" />,
  players: <path d="M10 9.5a3.2 3.2 0 1 0 0-6.4 3.2 3.2 0 0 0 0 6.4ZM4 17c0-3 2.6-5 6-5s6 2 6 5" />,
  stop: <path d="M7 2.8h6L17.2 7v6L13 17.2H7L2.8 13V7zM7.5 7.5l5 5M12.5 7.5l-5 5" />,
  play: <path d="M6.5 4v12l9-6z" />,
  plus: <path d="M10 4v12M4 10h12" />,
  search: <path d="M9 14.5a5.5 5.5 0 1 0 0-11 5.5 5.5 0 0 0 0 11ZM13 13l4 4" />,
  check: <path d="m4 10.5 4 4 8-9" />,
  cross: <path d="m5.5 5.5 9 9M14.5 5.5l-9 9" />,
  warn: <path d="M10 3.3 17.7 16.5H2.3zM10 8v4M10 14.2h.01" />,
  info: <path d="M10 17a7 7 0 1 0 0-14 7 7 0 0 0 0 14ZM10 9.5v4M10 6.7h.01" />,
  download: <path d="M10 3v9.5M6.5 9 10 12.5 13.5 9M4 16.5h12" />,
  upload: <path d="M10 13V3.5M6.5 7 10 3.5 13.5 7M4 16.5h12" />,
  text: <path d="M3.5 5h13M3.5 8.3h8M3.5 11.7h13M3.5 15h6" />,
  arrow: <path d="M4 10h12M11.5 5.5 16 10l-4.5 4.5" />,
  chevron: <path d="m7.5 5 5 5-5 5" />,
  clock: <path d="M10 17a7 7 0 1 0 0-14 7 7 0 0 0 0 14ZM10 6v4.2l2.8 1.6" />,
  economy: <path d="M8 9c3 0 5-1 5-2.5S11 4 8 4 3 5 3 6.5 5 9 8 9ZM3 6.5v4C3 12 5 13 8 13M13 6.5v1.7M12 16c2.8 0 5-1 5-2.5S14.8 11 12 11s-5 1-5 2.5S9.2 16 12 16Z" />,
  link: <path d="M8.5 11.5a3 3 0 0 0 4.3 0l2.8-2.8a3 3 0 0 0-4.3-4.3l-1 1M11.5 8.5a3 3 0 0 0-4.3 0l-2.8 2.8a3 3 0 0 0 4.3 4.3l1-1" />,
} satisfies Record<string, ReactNode>;

export type IconName = keyof typeof paths;

/** An icon only repeats what the text next to it says, so it is hidden from screen readers. */
export function Icon({ name }: { name: IconName }) {
  return <svg className="icon" viewBox="0 0 20 20" aria-hidden="true" focusable="false">{paths[name]}</svg>;
}
