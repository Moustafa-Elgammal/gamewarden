// Records the pictures and videos of the docs (docs/images/portal) from the demo stack. Started by
// media.sh. Every picture is taken in light and dark (NAME.webp, NAME-dark.webp). The videos have a
// drawn pointer and a caption for each step, and no sound.
import { execFileSync } from 'node:child_process';
import { createHash, createHmac, randomUUID } from 'node:crypto';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import net from 'node:net';
import { chromium } from 'playwright';

const P = 'http://127.0.0.1:18091';
const SSO = 'http://127.0.0.1:18090';
const OUT = '/media';
const WIDTH = 1120;
const HEIGHT = 780;

// The page must be at the portal's public address, which is on another container here.
const forward = net.createServer((c) => {
  const to = net.connect(18091, 'portal-local');
  c.pipe(to).pipe(c);
  for (const s of [c, to]) s.on('error', () => { c.destroy(); to.destroy(); });
});
await new Promise((ok) => forward.listen(18091, '127.0.0.1', ok));

const browser = await chromium.launch();
const pause = (ms) => new Promise((ok) => setTimeout(ok, ms));
const button = (page, name) => page.getByRole('button', { name, exact: true });
const ffmpeg = (...args) => execFileSync('ffmpeg', ['-y', '-loglevel', 'error', ...args], { stdio: 'inherit' });

async function person() {
  const context = await browser.newContext({ viewport: { width: WIDTH, height: HEIGHT }, deviceScaleFactor: 1.5, colorScheme: 'light', bypassCSP: true });
  // The image has no system font with a bold weight.
  await context.addInitScript(() => addEventListener('DOMContentLoaded', () => {
    const style = document.createElement('style');
    style.textContent = ':root { font-family: Inter, sans-serif !important; }';
    document.head.append(style);
  }));
  const page = await context.newPage();
  page.setDefaultTimeout(20000);
  return page;
}

/** One picture in both themes, as high as the page needs. `from` is scrolled to the top of its window. */
async function shot(page, name, height, from) {
  await page.evaluate(() => { document.activeElement?.blur(); scrollTo(0, 0); });
  const need = height ?? await page.evaluate(() => (document.querySelector('dialog[open]') ? 0 : Math.ceil(document.querySelector('main').getBoundingClientRect().bottom)));
  await page.setViewportSize({ width: WIDTH, height: height ?? (need ? Math.min(Math.max(need, 380), 1010) : HEIGHT) });
  if (from) await from.evaluate((e) => e.scrollIntoView({ block: 'start' }));
  for (const scheme of ['light', 'dark']) {
    await page.emulateMedia({ colorScheme: scheme });
    await pause(150);
    const png = '/tmp/shot.png';
    await page.screenshot({ path: png });
    ffmpeg('-i', png, '-c:v', 'libwebp', '-quality', '82', '-compression_level', '6', `${OUT}/${name}${scheme === 'dark' ? '-dark' : ''}.webp`);
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize({ width: WIDTH, height: HEIGHT });
  console.log('picture:', name);
}

// Drawn over the page while a video is recorded. A popover, so that it is above open dialogs too.
function overlay() {
  document.getElementById('media-overlay')?.remove();
  const host = document.createElement('div');
  host.id = 'media-overlay';
  host.popover = 'manual';
  Object.assign(host.style, { position: 'fixed', inset: '0', width: '100vw', height: '100vh', maxWidth: 'none', maxHeight: 'none', margin: '0', padding: '0', border: '0', background: 'none', pointerEvents: 'none', overflow: 'hidden' });
  const caption = document.createElement('div');
  Object.assign(caption.style, { position: 'absolute', left: '0', right: '0', bottom: '0', padding: '13px 24px', background: '#0c1f1c', color: '#fff', font: '600 19px/1.35 Inter, sans-serif', textAlign: 'center' });
  const ns = 'http://www.w3.org/2000/svg';
  const pointer = document.createElementNS(ns, 'svg');
  pointer.setAttribute('viewBox', '0 0 24 24');
  Object.assign(pointer.style, { position: 'absolute', left: '0', top: '0', width: '30px', height: '30px' });
  const arrow = document.createElementNS(ns, 'path');
  arrow.setAttribute('d', 'M3 2l7 18 2.6-7.4L20 10z');
  arrow.setAttribute('fill', '#0c1f1c');
  arrow.setAttribute('stroke', '#fff');
  arrow.setAttribute('stroke-width', '1.6');
  pointer.append(arrow);
  host.append(caption, pointer);
  document.documentElement.append(host);
  host.showPopover();
  window.mediaOverlay = {
    top: () => { host.hidePopover(); host.showPopover(); },
    say: (text) => { caption.textContent = text; },
    move: (x, y) => { pointer.style.transform = `translate(${x - 3}px, ${y - 2}px)`; },
    press: (x, y) => {
      const ring = document.createElement('div');
      Object.assign(ring.style, { position: 'absolute', left: `${x - 22}px`, top: `${y - 22}px`, width: '44px', height: '44px', borderRadius: '50%', border: '4px solid #e07a1f', boxSizing: 'border-box' });
      host.insertBefore(ring, pointer);
      ring.animate([{ transform: 'scale(.3)', opacity: 1 }, { transform: 'scale(1)', opacity: 0 }], { duration: 450 }).onfinish = () => ring.remove();
    },
  };
}

/** Records what `story` does. It gets say(text), tap(locator), type(locator, text) and choose(locator, value). */
async function video(page, name, story) {
  const dir = '/tmp/frames';
  rmSync(dir, { recursive: true, force: true });
  mkdirSync(dir);
  await page.evaluate(overlay);
  let at = { x: WIDTH / 2, y: HEIGHT / 2 };
  await page.evaluate(([x, y]) => window.mediaOverlay.move(x, y), [at.x, at.y]);

  const frames = [];
  const cdp = await page.context().newCDPSession(page);
  cdp.on('Page.screencastFrame', ({ data, metadata, sessionId }) => {
    const file = `${dir}/${String(frames.length).padStart(5, '0')}.jpg`;
    writeFileSync(file, Buffer.from(data, 'base64'));
    frames.push({ file, time: metadata.timestamp });
    cdp.send('Page.screencastFrameAck', { sessionId }).catch(() => {});
  });

  const top = () => page.evaluate(() => window.mediaOverlay.top());
  const go = async (locator) => {
    await locator.waitFor();
    await locator.scrollIntoViewIfNeeded();
    await top();
    const box = await locator.boundingBox();
    const to = { x: box.x + Math.min(box.width / 2, 120), y: box.y + box.height / 2 };
    for (let i = 1; i <= 16; i++) {
      const k = (1 - Math.cos((Math.PI * i) / 16)) / 2;
      await page.evaluate(([x, y]) => window.mediaOverlay.move(x, y), [at.x + (to.x - at.x) * k, at.y + (to.y - at.y) * k]);
      await pause(28);
    }
    at = to;
    await pause(180);
    await page.evaluate(([x, y]) => window.mediaOverlay.press(x, y), [at.x, at.y]);
  };
  const tools = {
    say: async (text, hold = 1500) => { await page.evaluate((t) => window.mediaOverlay.say(t), text); await top(); await pause(hold); },
    tap: async (locator) => { await go(locator); await locator.click(); await pause(500); await top(); await pause(300); },
    type: async (locator, text) => { await go(locator); await locator.fill(''); await locator.pressSequentially(text, { delay: 45 }); await pause(250); },
    choose: async (locator, value) => { await go(locator); await locator.selectOption(value); await pause(500); },
    look: (ms = 1500) => pause(ms),
  };
  await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 95, everyNthFrame: 1 });
  await story(tools);
  const end = Date.now() / 1000;
  await cdp.send('Page.stopScreencast');
  await cdp.detach();
  await page.evaluate(() => document.getElementById('media-overlay').remove());

  const lines = frames.map((f, i) => `file '${f.file}'\nduration ${Math.max((frames[i + 1]?.time ?? end) - f.time, 0.001).toFixed(3)}`);
  writeFileSync('/tmp/frames.txt', [...lines, `file '${frames.at(-1).file}'`].join('\n'));
  ffmpeg('-f', 'concat', '-safe', '0', '-i', '/tmp/frames.txt', '-vf', `fps=15,scale=${WIDTH}:${HEIGHT}:flags=lanczos,format=yuv420p`,
    '-c:v', 'libx264', '-preset', 'veryslow', '-crf', '25', '-movflags', '+faststart', '-map_metadata', '-1', `${OUT}/${name}.mp4`);
  console.log('video:', name, `${Math.round(end - frames[0].time)} s,`, frames.length, 'frames');
}

// What an authenticator app shows.
function totp(key) {
  let bits = '';
  for (const c of key.replaceAll(' ', '')) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const secret = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const mac = createHmac('sha1', secret).update(step).digest();
  return String((mac.readUInt32BE(mac[19] & 15) & 0x7fffffff) % 1e6).padStart(6, '0');
}

// What the studio's own server does: it says who is in a group, signed with the studio key (pkg/agentsig).
async function studioPut(path, value) {
  const body = JSON.stringify(value);
  const time = String(Math.floor(Date.now() / 1000));
  const id = randomUUID();
  const text = ['v1', time, 'dev-1', 'PUT', path, 'studio', id, createHash('sha256').update(body).digest('hex')].join('\n');
  const signature = createHmac('sha256', 'demo-signing-secret-city').update(text).digest('hex');
  const res = await fetch('http://gateway-city:8080' + path, { method: 'PUT', body, headers: {
    'Content-Type': 'application/json', 'X-AG-Key-Id': 'dev-1', 'X-AG-Timestamp': time, 'X-AG-Player': 'studio', 'X-AG-Idempotency-Key': id, 'X-AG-Signature': signature,
  } });
  if (!res.ok) throw new Error(`${path}: ${res.status} ${await res.text()}`);
}

async function join(page, link, name, password, pictures = false) {
  await page.goto(link);
  await page.getByLabel('Email').fill(`${name}@example.com`);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await page.getByRole('img', { name: 'QR code' }).waitFor();
  await page.getByLabel('Code from the app').fill(totp(await page.locator('.key').innerText()));
  if (pictures) await shot(page, 'join', 1010);
  await button(page, 'Create account').click();
  await page.getByRole('heading', { name: 'Save your recovery codes' }).waitFor();
  if (pictures) await shot(page, 'recovery-codes');
  await button(page, 'I saved them').click();
}

const you = await person();
const lee = await person();
const open = async (page, tab) => { await page.goto(`${P}/#/games/city${tab ? `/${tab}` : ''}`); };
const dialog = (page) => page.getByRole('dialog');
const row = (page, text) => page.getByRole('row').filter({ hasText: text });
const tab = (page, name) => page.getByRole('link', { name, exact: true });
const closed = (page) => dialog(page).waitFor({ state: 'detached' });

try {
  // Tutorial 13: the first admin, the first game, the pages.
  await join(you, `${P}/#/join/demo-setup-code-0123456789`, 'you', 'correct horse battery', true);
  await you.getByText('No games yet').waitFor();
  await button(you, 'Add game').first().click();
  const add = dialog(you);
  const fields = [['Name', 'Tiny City'], ['Id', 'city'], ['Gateway address', 'http://gateway-city:8080'], ['Admin key', 'demo-admin-key-city']];
  for (const [label, value] of fields) await add.getByLabel(label, { exact: label !== 'Gateway address' }).fill(value);
  await shot(you, 'add-game');
  await you.keyboard.press('Escape');
  await closed(you);

  await video(you, 'tour', async ({ say, tap, type, look }) => {
    await say('Add a game: its gateway address and an admin key');
    await tap(button(you, 'Add game').first());
    for (const [label, value] of fields) await type(add.getByLabel(label, { exact: label !== 'Gateway address' }), value);
    await tap(button(add, 'Add game'));
    await you.getByText('Connected').waitFor();
    await say('Connected. The portal keeps the key encrypted');
    await tap(tab(you, 'Tiny City'));
    await you.getByText('Successful calls').waitFor();
    await say('Overview: what agents did in the last hour', 2200);
    await tap(tab(you, 'Tools'));
    await row(you, 'sell_resource').waitFor();
    await say('Tools: limits and use of every tool', 2200);
    await tap(row(you, 'sell_resource').getByRole('link'));
    await row(you, 'invalid_arguments').waitFor();
    await say('Activity: who used it, and why a call was refused', 2400);
    await tap(tab(you, 'Players'));
    await you.getByText('Helper of bob').waitFor();
    await say('Players: who is active, and which agents they linked', 1200);
    await look(1600);
  });
  await you.goto(`${P}/#/games`);
  await you.getByText('Connected').waitFor();
  await shot(you, 'games');
  await open(you, '');
  await you.getByText('Successful calls').waitFor();
  await shot(you, 'overview');
  await tab(you, 'Tools').click();
  await row(you, 'sell_resource').waitFor();
  await shot(you, 'tools');
  await row(you, 'sell_resource').getByRole('link').click();
  await row(you, 'invalid_arguments').waitFor();
  await shot(you, 'activity');
  await tab(you, 'Players').click();
  await you.getByText('Helper of bob').waitFor();
  await shot(you, 'players');

  // Tutorial 16: roles and invites.
  await tab(you, 'Staff').click();
  await you.getByRole('heading', { name: 'Roles' }).waitFor();
  await video(you, 'staff-access', async ({ say, tap, type, choose, look }) => {
    await say('The night shift may stop a tool, and nothing else');
    await tap(button(you, 'New role'));
    await type(dialog(you).getByLabel('Name', { exact: true }), 'Night shift');
    await tap(dialog(you).getByLabel('Stop and start tools'));
    await look(700);
    await tap(button(you, 'Create role'));
    await button(you, 'Edit role Night shift').waitFor();
    await say('Invite a person: choose a role for each game');
    await tap(button(you, 'Invite'));
    await choose(you.getByLabel('Tiny City'), 'Night shift');
    await tap(button(you, 'Create link'));
    await say('Send them the link. It works once, for 72 hours', 2600);
  });
  await button(you, 'Done').click();
  await shot(you, 'roles');
  await button(you, 'Edit role Night shift').click();
  await shot(you, 'role');
  await you.keyboard.press('Escape');
  await closed(you);
  await button(you, 'Invite').click();
  await you.getByLabel('Tiny City').selectOption('team_lead');
  await shot(you, 'invite');
  await button(you, 'Create link').click();
  const invite = await you.getByLabel('Invite link').inputValue();
  await button(you, 'Done').click();
  await join(lee, invite, 'lee', 'a small green lamp');
  await lee.getByText('Connected').waitFor();

  // Tutorial 14: an incident.
  await open(lee, 'tools');
  await button(lee, 'Stop sell_resource').waitFor();
  await video(lee, 'stop-a-tool', async ({ say, tap, type }) => {
    await say('A bug: agents sell at the wrong price');
    await tap(button(lee, 'Stop sell_resource'));
    await type(lee.getByLabel('Reason'), 'Wrong price since 14:00');
    await say('Give a reason. It goes into the staff log', 1200);
    await tap(button(lee, 'Stop now'));
    await button(lee, 'Start again: sell_resource').waitFor();
    await say('Stopped. The next call of every agent is refused', 2200);
    await tap(tab(lee, 'Overview'));
    await lee.getByText('sell_resource is stopped for everybody').waitFor();
    await say('Everybody sees it on the overview', 2000);
    await say('Fixed? Start it again', 900);
    await tap(button(lee, 'Start again: sell_resource'));
    await lee.getByText('Stopped now').waitFor({ state: 'detached' });
    await say('Agents can use it from the next call on', 1800);
  });
  await open(lee, 'tools');
  await button(lee, 'Stop sell_resource').click();
  await lee.getByLabel('Reason').fill('Wrong price since 14:00');
  await shot(lee, 'stop');
  await button(lee, 'Stop now').click();
  await button(lee, 'Start again: sell_resource').waitFor();
  await tab(lee, 'Overview').click();
  await lee.getByText('sell_resource is stopped for everybody').waitFor();
  await shot(lee, 'stopped');
  await button(lee, 'Start again: sell_resource').click();
  await lee.getByText('Stopped now').waitFor({ state: 'detached' });
  await open(lee, 'players');
  await button(lee, 'Stop tools for bob').click();
  await lee.getByLabel('Reason').fill('Reported for selling all day');
  await shot(lee, 'stop-player');
  await lee.keyboard.press('Escape');
  await open(you, 'players');
  await button(you, 'Cut off Helper of bob of bob').click();
  await shot(you, 'cut-off');
  await you.keyboard.press('Escape');
  await closed(you);

  // Tutorial 15: change the tools.
  await open(lee, 'changes');
  await button(lee, 'New draft').click();
  await lee.getByLabel('What changes?').fill('Lower the daily sell limit');
  await button(lee, 'Make draft').click();
  await button(lee, 'Edit sell_resource').click();
  await dialog(lee).getByLabel('Amount a day').fill('200');
  await shot(lee, 'edit-tool', 1000);
  await button(lee, 'Save to draft').click();
  await closed(lee);
  await lee.locator('.diff').waitFor();
  await shot(lee, 'draft');
  await button(lee, 'Edit as text').click();
  await dialog(lee).getByLabel('Manifest', { exact: true }).waitFor();
  await shot(lee, 'edit-as-text');
  await button(dialog(lee), 'Cancel').click();
  await closed(lee);
  await open(you, 'changes');
  await tab(you, 'Lower the daily sell limit').click();
  await button(you, 'Publish').click();
  await shot(you, 'publish');
  await button(dialog(you), 'Publish').click();
  await button(you, 'Roll back to version 1').waitFor();
  await shot(you, 'changes');
  await you.goto(`${P}/#/games/city/version?id=1`);
  await you.locator('.diff').waitFor();
  await shot(you, 'version');
  await button(you, 'Roll back to this version').click();
  await button(dialog(you), 'Roll back').click();
  await you.getByRole('heading', { name: 'Version 1 Live' }).waitFor();

  await open(you, 'changes');
  await video(you, 'change-a-limit', async ({ say, tap, type, look }) => {
    await say('A draft changes nothing in the game');
    await tap(button(you, 'New draft'));
    await type(you.getByLabel('What changes?'), 'Raise the daily sell limit');
    await tap(button(you, 'Make draft'));
    await say('Change the daily limit of one tool', 700);
    await tap(button(you, 'Edit sell_resource'));
    await type(dialog(you).getByLabel('Amount a day'), '400');
    await tap(button(you, 'Save to draft'));
    await closed(you);
    await you.locator('.diff').evaluate((e) => e.scrollIntoView({ block: 'center', behavior: 'smooth' }));
    await say('The page shows what is different from the live tools', 2400);
    await tap(button(you, 'Publish'));
    await say('Publish. Agents get the new limit within seconds', 1400);
    await tap(button(dialog(you), 'Publish'));
    await button(you, 'Roll back to version 1').waitFor();
    await say('A mistake? Every version is kept', 1500);
    await tap(button(you, 'Roll back to version 1'));
    await tap(button(dialog(you), 'Roll back'));
    await row(you, 'Version 1').getByText('Live').waitFor();
    await say('Version 1 is live again');
    await look(1200);
  });

  // Limits for the whole game, for groups and for a season, and the Economy page.
  const day = (n) => new Date(Date.now() + n * 864e5).toISOString().slice(0, 10);
  const part = (name) => dialog(you).getByRole('button', { name: new RegExp(`^${name}`) });
  const inGroup = (name) => dialog(you).getByRole('group', { name, exact: true }).getByLabel('Amount a day');
  await open(you, 'changes');
  await button(you, 'New draft').click();
  await you.getByLabel('What changes?').fill('Winter event');
  await button(you, 'Make draft').click();
  await button(you, 'Add groups').click();
  await dialog(you).getByLabel('Names of the groups').fill('established\nsubscriber');
  await button(you, 'Save to draft').click();
  await closed(you);
  await button(you, 'Edit sell_resource').click();
  await dialog(you).getByLabel('Amount a day').fill('50');
  await part('Limits for all players together').click();
  await dialog(you).getByLabel('Amount, all players together').fill('2000000');
  await part('Other limits for a group').click();
  await inGroup('established').fill('300');
  await inGroup('subscriber').fill('600');
  await shot(you, 'edit-tool-groups', 1000, part('Limits for all players together'));
  await part('Limits for all players together').click();
  await part('Other limits for a group').click();
  await part('Other limits for a season').click();
  await button(you, 'Add season').click();
  await dialog(you).getByLabel('Season name').fill('winter-event');
  await dialog(you).getByLabel('Begins').fill(`${day(-1)}T00:00`);
  await dialog(you).getByLabel('Ends').fill(`${day(13)}T00:00`);
  await dialog(you).getByLabel('Amount a day').last().fill('90');
  await shot(you, 'edit-tool-season', 1000, part('Other limits for a season'));
  await button(you, 'Save to draft').click();
  await closed(you);
  await you.locator('.diff').getByText('Season winter-event').first().waitFor();
  await button(you, 'Publish').click();
  await button(dialog(you), 'Publish').click();
  await button(you, 'Roll back to version 1').waitFor();
  await open(you, 'tools');
  await row(you, 'sell_resource').getByText('Season winter-event is on').waitFor();
  await you.getByText('Published. Agents get').waitFor({ state: 'detached' });
  await studioPut('/v1/studio/player-groups', { players: ['erin'], group: 'subscriber', until: `${day(30)}T00:00:00Z` });
  await open(you, 'players');
  await you.getByLabel('Agents of player').fill('erin');
  await button(you, 'Find').click();
  await you.getByText('erin is in the group subscriber until').waitFor();
  await shot(you, 'player-group');
  // A month of made-up days, because the demo's players only started a minute ago.
  const rows = Array.from({ length: 30 }, (_, i) => [
    { day: day(i - 29), tool: 'sell_resource', unit: 'coins', flow: 'in', calls: 900, total: 41000 + ((i * 7919) % 23) * 1400 + (i > 26 ? 80000 : 0), unknown_calls: i === 9 ? 3 : 0, unmeasured: 0 },
    { day: day(i - 29), tool: 'build_structure', unit: 'coins', flow: 'out', calls: 300, total: 30000 + ((i * 104729) % 19) * 1600, unknown_calls: 0, unmeasured: 0 }]).flat();
  await you.route('**/read/economy*', (r) => r.fulfill({ json: { from: day(-29), to: day(0), rows,
    today: [{ tool: 'sell_resource', calls: 41200, amount: 1730220, unknown_calls: 12, unknown_amount: 840, calls_cap: 0, amount_cap: 2000000 }] } }));
  await open(you, 'economy');
  await you.getByText('Almost used up: sell_resource').waitFor();
  await shot(you, 'economy', 1230);
  await you.unrouteAll();
  await open(you, 'changes');
  await button(you, 'Roll back to version 1').click();
  await button(dialog(you), 'Roll back').click();
  await row(you, 'Version 1').getByText('Live').waitFor();

  // A second person has to publish.
  await you.goto(`${P}/#/games`);
  await button(you, 'Edit Tiny City').click();
  await you.getByLabel('A second person must publish changes').check();
  await shot(you, 'second-person-setting');
  await button(you, 'Save').click();
  await closed(you);
  await open(you, 'changes');
  await button(you, 'New draft').click();
  await you.getByLabel('What changes?').fill('Allow bigger sales');
  await button(you, 'Make draft').click();
  await button(you, 'Edit sell_resource').click();
  await dialog(you).getByLabel('Amount a day').fill('500');
  await button(you, 'Save to draft').click();
  await closed(you);
  await you.getByText('somebody else has to publish it').waitFor();
  await shot(you, 'second-person');

  // Tutorial 16 again: change, block and reset a person, and the log.
  await you.goto(`${P}/#/staff`);
  await button(you, 'Edit lee@example.com').click();
  await shot(you, 'edit-person');
  await button(you, 'Reset password and app').click();
  await button(you, 'Create link').click();
  await you.getByLabel('Reset link').waitFor();
  await shot(you, 'reset-link');
  await button(you, 'Done').click();
  await tab(you, 'Log').click();
  await you.getByText('Invited a person').first().waitFor();
  await shot(you, 'log', 640);

  // Tutorial 17: a studio account.
  const ada = await person();
  await ada.goto(SSO);
  await ada.getByRole('link', { name: 'Sign in with your studio account' }).waitFor();
  await shot(ada, 'sign-in-studio', 420);
} catch (e) {
  for (const [i, c] of browser.contexts().entries()) await c.pages()[0]?.screenshot({ path: `${OUT}/failure-${i}.png` });
  console.error(e);
  process.exitCode = 1;
}
await browser.close();
forward.close();
