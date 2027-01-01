// Clicks through the portal as two people and checks every screen: axe WCAG 2 A and AA, no
// sideways scrolling, no console errors, light and dark, desktop and phone. Started by check.sh.
import { createHmac } from 'node:crypto';
import { readFile, writeFile } from 'node:fs/promises';
import net from 'node:net';
import AxeBuilder from '@axe-core/playwright';
import { chromium } from 'playwright';
import { uiProblems } from './ui-rules.mjs'; // from site/audit

const P = 'http://127.0.0.1:18090';
const LOCAL = 'http://127.0.0.1:18091'; // the portal without an identity provider
const problems = [];
const browser = await chromium.launch();

let strange = false; // while a page gets nonsense on purpose, React reports it

async function person(name, expected = '401|404|409|422') {
  const context = await browser.newContext({ viewport: { width: 1280, height: 800 } });
  const page = await context.newPage();
  page.setDefaultTimeout(15000);
  page.on('console', (m) => {
    // The browser reports these answers as errors, and all are meant: 401 when the start page asks
    // who is signed in, 409 for the taken id below, 422 for a tool with a mistake, 404 for the game without a relay.
    if (m.type() === 'error' && !strange && !new RegExp(`status of (${expected})`).test(m.text())) problems.push(`${name}: console: ${m.text()}`);
  });
  page.on('pageerror', (e) => problems.push(`${name}: ${e}`));
  return {
    page,
    async signIn(url) {
      await page.goto(url);
      await page.fill('input[name=login]', `${name}@example.com`);
      await page.fill('input[name=password]', 'password');
      await page.click('button[type=submit]');
      await page.waitForURL(P + '/**');
    },
    async check(screen) {
      for (const scheme of ['light', 'dark']) {
        for (const [width, height] of [[1280, 800], [390, 844], [320, 256]]) { // 320 by 256 is 1280 by 1024 at 400% zoom
          await page.emulateMedia({ colorScheme: scheme });
          await page.setViewportSize({ width, height });
          const { violations } = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa']).analyze();
          for (const v of violations) problems.push(`${screen} ${scheme} ${width}: ${v.id}: ${v.nodes.map((n) => n.target).join(', ')}`);
          for (const p of await uiProblems(page)) problems.push(`${screen} ${scheme} ${width}: ${p}`);
          await page.screenshot({ path: `/out/${screen}-${scheme}-${width}.png` });
        }
      }
      await page.setViewportSize({ width: 1280, height: 800 });
      console.log('checked:', screen);
    },
  };
}

// Does everything up to a new role with the keyboard alone, and checks where the focus is.
async function keyboardOnly(page) {
  const focus = () => page.evaluate(() => {
    const e = document.activeElement;
    const style = getComputedStyle(e);
    return { name: e.getAttribute('aria-label') ?? e.textContent?.trim() ?? '', dialog: !!e.closest('dialog'), ring: style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) >= 2 };
  });
  const tabTo = async (name) => {
    for (let i = 0; i < 60; i++) {
      await page.keyboard.press('Tab');
      const f = await focus();
      if (f.name === name) {
        if (!f.ring) problems.push(`keyboard: no visible focus on ${name}`);
        return;
      }
    }
    throw new Error(`keyboard: cannot reach ${name}`);
  };
  await page.evaluate(() => document.activeElement?.blur());
  await tabTo('Staff');
  await page.keyboard.press('Enter');
  await page.getByRole('heading', { name: 'Roles' }).waitFor();
  await tabTo('New role');
  await page.keyboard.press('Enter');
  await page.getByRole('dialog').waitFor();
  for (let i = 0; i < 25; i++) {
    await page.keyboard.press('Tab');
    const f = await focus();
    if (!f.dialog && (await page.evaluate(() => document.activeElement !== document.body))) problems.push(`keyboard: the focus leaves the dialog to ${f.name}`);
  }
  await page.keyboard.press('Escape');
  await page.getByRole('dialog').waitFor({ state: 'detached' });
  if ((await focus()).name !== 'New role') problems.push(`keyboard: after closing, the focus is on "${(await focus()).name}"`);
  console.log('checked: keyboard');
}

const button = (page, name) => page.getByRole('button', { name, exact: true });
// A draft changes nothing for agents.
async function amountIsLive(page) {
  const live = await (await page.request.get(`${P}/api/games/city/read/tools`)).json();
  if (live.version.id !== 1 || live.manifest.tools.find((t) => t.name === 'sell_resource').caps.per_day_amount !== 300) problems.push('a draft changed the live tools');
}

async function addGame(page, id, name) {
  await button(page, 'Add game').first().click();
  const form = page.getByRole('dialog');
  await form.getByLabel('Name', { exact: true }).fill(name);
  await form.getByLabel('Id', { exact: true }).fill(id);
  await form.getByLabel('Gateway address').fill(`http://gateway-${id}:8080`);
  await form.getByLabel('Admin key', { exact: true }).fill(`demo-admin-key-${id}`);
  return form;
}

// What an authenticator app shows. A code works once, so ahead gives the next one.
function totp(key, ahead = 0) {
  let bits = '';
  for (const c of key.replaceAll(' ', '')) bits += 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'.indexOf(c).toString(2).padStart(5, '0');
  const secret = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const step = Buffer.alloc(8);
  step.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000) + ahead));
  const mac = createHmac('sha1', secret).update(step).digest();
  return String((mac.readUInt32BE(mac[19] & 15) & 0x7fffffff) % 1e6).padStart(6, '0');
}

// A studio without an identity provider: passwords, authenticator codes, reset links, own roles.
async function withoutProvider() {
  // The page must be at the portal's public address, which is on another container here.
  const forward = net.createServer((c) => {
    const to = net.connect(18091, 'portal-local');
    c.pipe(to).pipe(c);
    for (const s of [c, to]) s.on('error', () => { c.destroy(); to.destroy(); });
  });
  await new Promise((ok) => forward.listen(18091, '127.0.0.1', ok));
  const max = await person('max', '401|409'); // the admin
  const kim = await person('kim', '401|403');
  const secrets = {};
  // Fills in the page that an invite or a reset link opens, and returns the recovery codes.
  const enroll = async ({ page }, name, password, isNew = true) => {
    if (isNew) await page.getByLabel('Email').fill(`${name}@example.com`);
    await page.getByLabel('Password', { exact: true }).fill(password);
    await page.getByRole('img', { name: 'QR code' }).waitFor();
    secrets[name] = await page.locator('.key').innerText();
    await page.getByLabel('Code from the app').fill(totp(secrets[name]));
    await button(page, isNew ? 'Create account' : 'Save').click();
    await page.getByRole('heading', { name: 'Save your recovery codes' }).waitFor();
    return page.locator('.codes li').allInnerTexts();
  };

  await max.page.goto(LOCAL + '/#/join/demo-setup-code-0123456789');
  await max.page.getByRole('heading', { name: 'Join the studio portal' }).waitFor();
  await max.check('join');
  await enroll(max, 'max', 'correct horse battery');
  await max.check('recovery-codes');
  await button(max.page, 'I saved them').click();
  await max.page.getByText('No games yet').waitFor();

  await keyboardOnly(max.page);
  await button(max.page, 'New role').click();
  await max.page.getByLabel('Name', { exact: true }).fill('Night shift');
  await max.page.getByLabel('Stop and start tools').check();
  await max.check('new-role');
  await button(max.page, 'Create role').click();
  await button(max.page, 'Edit role Night shift').waitFor();
  await button(max.page, 'Invite').click();
  await max.page.getByLabel('All games').selectOption('Night shift');
  await button(max.page, 'Create link').click();
  const invite = await max.page.getByLabel('Invite link').inputValue();
  await button(max.page, 'Done').click();
  await button(max.page, 'Delete role Night shift').click();
  await button(max.page.getByRole('dialog'), 'Delete').click();
  await max.page.getByRole('alert').filter({ hasText: 'open invite' }).waitFor();
  await max.page.keyboard.press('Escape');

  await kim.page.goto(invite);
  const codes = await enroll(kim, 'kim', 'a small green lamp');
  await button(kim.page, 'I saved them').click();
  await kim.page.getByText('No games').first().waitFor();
  if (await kim.page.getByRole('link', { name: 'Staff' }).count()) problems.push('kim sees Staff');
  await button(kim.page, 'Password').click();
  await kim.page.getByLabel('Current password').fill('a small green lamp');
  await kim.page.getByLabel('Code', { exact: true }).fill(codes[0]);
  await kim.page.getByLabel('New password').fill('a large green lamp');
  await kim.check('change-password');
  await button(kim.page, 'Change').click();
  await kim.page.getByText('Your password is changed').waitFor();
  await button(kim.page, 'Sign out').click();

  const signIn = async (password, code) => {
    await kim.page.getByLabel('Email').fill('kim@example.com');
    await kim.page.getByLabel('Password', { exact: true }).fill(password);
    await kim.page.getByLabel('Code', { exact: true }).fill(code);
    await button(kim.page, 'Sign in').click();
  };
  await button(kim.page, 'Sign in').waitFor();
  await signIn('a small green lamp', codes[1]);
  await kim.page.getByRole('alert').filter({ hasText: 'did not work' }).waitFor();
  await kim.check('sign-in-password');
  await signIn('a large green lamp', totp(secrets.kim, 1));
  await button(kim.page, 'Sign out').waitFor();

  // Kim loses the phone. The admin makes a link, and using it ends the open session.
  await max.page.reload();
  await button(max.page, 'Edit kim@example.com').click();
  await button(max.page, 'Reset password and app').click();
  await button(max.page, 'Create link').click();
  const reset = await max.page.getByLabel('Reset link').inputValue();
  await max.check('reset-link');
  await button(max.page, 'Done').click();
  await max.check('staff-roles');
  await max.page.setViewportSize({ width: 390, height: 844 });
  const edit = await button(max.page, 'Edit role Night shift').boundingBox();
  if (!edit || edit.x + edit.width > 390) problems.push('on a phone the role Edit button is off the screen');
  const phone = await person('kim', '401|403');
  await phone.page.goto(reset);
  await phone.page.getByText('For kim@example.com').waitFor();
  await phone.check('reset');
  await enroll(phone, 'kim', 'a brand new lamp', false);
  await kim.page.reload();
  await button(kim.page, 'Sign in').waitFor();
  await signIn('a brand new lamp', totp(secrets.kim, 1));
  await button(kim.page, 'Sign out').waitFor();
  forward.close();
}

try {
  const ada = await person('ada');
  const lee = await person('lee');

  await lee.page.goto(P);
  await lee.page.getByRole('link', { name: 'Sign in with your studio account' }).waitFor();
  await lee.check('sign-in');
  await lee.signIn(P + '/login');
  await lee.page.getByRole('alert').filter({ hasText: 'no access' }).waitFor();

  await ada.signIn(P + '/#/join/demo-setup-code-0123456789');
  await ada.page.getByText('No games yet').waitFor();
  const form = await addGame(ada.page, 'city', 'Tiny City');
  await ada.check('add-game');
  await button(form, 'Add game').click();
  await button(await addGame(ada.page, 'arena', 'Star Arena'), 'Add game').click();
  for (let i = 0; i < 20 && (await ada.page.getByText('Connected').count()) < 2; i++) {
    await ada.page.waitForTimeout(500);
    if (i % 4 === 3) await ada.page.reload(); // a gateway may still be starting
  }
  if ((await ada.page.getByText('Connected').count()) !== 2) problems.push('both games should be connected');
  await ada.check('games-admin');

  // The id is taken: the form stays open and says so.
  const again = await addGame(ada.page, 'city', 'Copy');
  await button(again, 'Add game').click();
  await again.getByRole('alert').filter({ hasText: 'taken' }).waitFor();
  await ada.page.keyboard.press('Escape');
  await again.waitFor({ state: 'detached' });

  await ada.page.getByRole('link', { name: 'Staff' }).click();
  await button(ada.page, 'Invite').click();
  await ada.page.getByLabel('Tiny City').selectOption('team_lead');
  await ada.check('invite');
  await button(ada.page, 'Create link').click();
  const link = await ada.page.getByLabel('Invite link').inputValue();
  await button(ada.page, 'Done').click();

  await lee.signIn(link);
  await lee.page.getByRole('heading', { name: 'Tiny City' }).waitFor();
  await lee.page.getByText('Connected').waitFor();
  if (await lee.page.getByText('Star Arena').count()) problems.push('lee sees the other game');
  for (const name of ['Staff', 'Log']) if (await lee.page.getByRole('link', { name }).count()) problems.push(`lee sees ${name}`);
  if (await button(lee.page, 'Add game').count()) problems.push('lee can add games');
  await lee.check('games-team-lead');

  // The team lead finds who used a tool today.
  await lee.page.getByRole('link', { name: 'Tiny City' }).click();
  await lee.page.getByText('Successful calls').waitFor();
  await lee.page.locator('dd', { hasText: /^4$/ }).waitFor();
  await lee.check('overview');
  await lee.page.getByRole('link', { name: 'Tools', exact: true }).click();
  const sell = lee.page.getByRole('row').filter({ hasText: 'sell_resource' });
  await sell.getByText('300 quantity a day').waitFor();
  await lee.check('tools');

  // A gateway that sends nonsense breaks the list, not the page. Stopping the game still works.
  strange = true;
  await lee.page.route('**/read/tools', (r) => r.fulfill({ json: { manifest: { tools: [{ name: { a: 1 } }] } } }));
  await lee.page.reload();
  await lee.page.getByRole('alert').filter({ hasText: 'The list of tools cannot be shown' }).waitFor();
  await lee.check('tools-broken');
  await button(lee.page, 'Stop every tool').click();
  await lee.page.getByRole('dialog').getByLabel('Reason').waitFor();
  await lee.page.keyboard.press('Escape');
  await lee.page.route('**/read/usage*', (r) => r.fulfill({ json: { tools: 5 } }));
  await lee.page.getByRole('link', { name: 'Overview', exact: true }).click();
  await lee.page.getByRole('alert').filter({ hasText: 'This part cannot be shown' }).waitFor();
  await lee.page.unrouteAll();

  // When the gateway goes away, nothing says that all is well, also where the last answer said so.
  await lee.page.clock.install();
  await lee.page.reload();
  await lee.page.getByText('Nothing is stopped.').waitFor();
  await lee.page.route('**/read/switches', (r) => r.fulfill({ status: 502, json: { error: 'gateway_unreachable' } }));
  await lee.page.clock.fastForward(31000);
  await lee.page.getByText('Nothing is stopped.').waitFor({ state: 'detached' });
  await lee.page.getByRole('link', { name: 'Tools', exact: true }).click();
  await sell.getByText('Unknown', { exact: true }).waitFor();
  // A game client chooses its own codes. Every one is only text.
  const events = ['__proto__', 'constructor', 'out_of_stock'].map((code, i) => ({ id: i + 1, time: new Date().toISOString(), player: 'alice', tool: 'sell_resource', tier: 'medium', outcome: 'denied', code }));
  await lee.page.route('**/read/activity*', (r) => r.fulfill({ json: { events } }));
  await lee.page.getByRole('link', { name: 'Activity', exact: true }).click();
  for (const { code } of events) await lee.page.getByRole('cell').getByText(code, { exact: true }).waitFor();
  await lee.page.getByRole('alert').filter({ hasText: 'Nobody can tell right now what is stopped' }).waitFor();
  await lee.page.unrouteAll();
  await lee.page.reload();
  await lee.page.getByRole('link', { name: 'Tools', exact: true }).click(); // the way out is still there
  await sell.getByText('300 quantity a day').waitFor();
  strange = false;

  await sell.getByRole('link').click();
  await lee.page.getByRole('row').filter({ hasText: 'invalid_arguments' }).getByText('The agent sent a value that is not allowed').waitFor();
  await lee.page.getByLabel('Result').selectOption('ok');
  await button(lee.page, 'Show').click();
  await lee.page.getByText('invalid_arguments').waitFor({ state: 'detached' });
  const who = lee.page.getByRole('row').filter({ hasText: 'sell_resource' });
  await who.first().waitFor(); // the list is empty while the filtered one loads
  if ((await who.count()) !== 1 || !(await who.innerText()).includes('alice')) problems.push('the tool was used by alice, once');
  await lee.check('activity');
  const [csv] = await Promise.all([lee.page.waitForEvent('download'), lee.page.getByRole('link', { name: 'Export CSV' }).click()]);
  if (csv.suggestedFilename() !== 'city-activity.csv') problems.push(`export is called ${csv.suggestedFilename()}`);
  await lee.page.getByLabel('Tool').selectOption('');
  await lee.page.getByLabel('Player').fill('bob');
  await button(lee.page, 'Show').click();
  await lee.page.getByRole('row').filter({ hasText: 'player.grant.coach' }).getByText('(decided by the player)').waitFor();
  await lee.page.getByRole('link', { name: 'Players', exact: true }).click();
  await lee.page.getByText('Helper of bob').waitFor();
  await lee.page.locator('.names').getByText('alice').waitFor();
  if (await lee.page.getByRole('button', { name: /Cut off/ }).count()) problems.push('lee can cut off agents');
  await lee.check('players');

  // The team lead stops a tool for everybody, sees it on the overview, and starts it again.
  await lee.page.getByRole('link', { name: 'Tools', exact: true }).click();
  await button(lee.page, 'Stop sell_resource').click();
  await lee.page.getByLabel('Reason').fill('price bug');
  await lee.check('stop');
  await button(lee.page, 'Stop now').click();
  await lee.page.getByRole('status').getByText('Stopped. Agents are refused').waitFor();
  await button(lee.page, 'Start again: sell_resource').waitFor();
  // Every page of the game says that something is stopped, and has the button that stops everything.
  for (const name of ['Changes', 'Activity', 'Players']) {
    await lee.page.getByRole('link', { name, exact: true }).click();
    await lee.page.getByText('Something is stopped in this game.').waitFor();
    await button(lee.page, 'Stop every tool').waitFor();
  }
  await lee.page.getByRole('link', { name: 'See what is stopped' }).click();
  await lee.page.getByText('sell_resource is stopped for everybody').waitFor();
  await lee.check('overview-stopped');
  await button(lee.page, 'Start again: sell_resource').click();
  await lee.page.getByText('Stopped now').waitFor({ state: 'detached' });

  // Tools from before the gateway had a rule can still be opened in a draft, and corrected one by one. The live
  // tools are made old on their way to the browser. Everything the draft does goes to the real gateway.
  {
    const p = lee.page;
    const live = '**/api/games/city/read/tools';
    await p.route(live, async (route) => {
      const response = await route.fetch();
      const json = await response.json();
      const sell = json.manifest.tools.find((t) => t.name === 'sell_resource');
      delete sell.params.quantity.min;
      json.manifest.tools.find((t) => t.name === 'get_city_state').http.url += '?view=all';
      await route.fulfill({ response, json });
    });
    await p.getByRole('link', { name: 'Changes', exact: true }).click();
    await button(p, 'New draft').click();
    await p.getByLabel('What changes?').fill('Keep the new rules');
    await button(p, 'Make draft').click();
    const need = p.locator('.notice').filter({ hasText: 'need a correction' });
    await need.getByText('get_city_state: The path cannot have').waitFor();
    await need.getByText('sell_resource: The amount a day counts the input quantity').waitFor();
    await lee.check('draft-old-tools');
    const form = p.getByRole('dialog');
    await button(p, 'Edit sell_resource').click();
    await button(form, 'Save to draft').click();
    await form.getByRole('alert').filter({ hasText: 'Give quantity a smallest value of 0 or more' }).waitFor();
    await form.getByLabel('Smallest').fill('1');
    await button(form, 'Save to draft').click();
    await form.waitFor({ state: 'detached' });
    await need.getByText('sell_resource').waitFor({ state: 'detached' });
    await button(p, 'Edit get_city_state').click();
    const path = form.getByLabel('Path');
    await path.fill((await path.inputValue()).split('?')[0]);
    await button(form, 'Save to draft').click();
    await form.waitFor({ state: 'detached' });
    await need.waitFor({ state: 'detached' });
    await p.unroute(live);
    await button(p, 'Discard').click();
    await button(p.getByRole('dialog'), 'Discard').click();
    await p.getByRole('dialog').waitFor({ state: 'detached' });
  }

  // Edit on the Tools page makes a draft, and nothing goes live. The draft can be edited as text too.
  {
    const p = lee.page;
    const form = p.getByRole('dialog');
    await p.getByRole('link', { name: 'Tools', exact: true }).click();
    await p.getByText('These tools come from version 1 of the game’s manifest.').waitFor();
    await button(p, 'Edit sell_resource').click();
    await form.getByLabel('Amount a day').fill('250');
    await button(form, 'Save to draft').click();
    await p.getByRole('heading', { name: 'Change sell_resource' }).waitFor();
    const diff = p.locator('.diff').filter({ hasText: 'Amount a day' });
    await diff.getByText('250').waitFor();
    await p.getByRole('status').getByText('Your change is in a draft').waitFor();

    await button(p, 'Edit as text').click();
    const area = form.getByLabel('Manifest', { exact: true });
    const saveText = async () => { await button(form, 'Save to draft').click(); await form.waitFor({ state: 'detached' }); };
    const alert = (text) => form.getByRole('alert').filter({ hasText: text }).waitFor();
    const lineWith = (text, part) => text.slice(0, text.indexOf(part)).split('\n').length;
    // YAML first. Saved as it is, it changes nothing, so what the page writes means the same to the gateway.
    const yaml = await area.inputValue();
    if (!yaml.includes('  - name: sell_resource\n') || !yaml.includes('per_day_amount: 250\n')) problems.push(`this is not YAML: ${yaml.slice(0, 200)}`);
    await lee.check('edit-as-text');
    await saveText();
    await diff.getByText('250').waitFor();
    if ((await p.locator('.diff').count()) !== 1) problems.push('saving the YAML as it was changed something');
    await button(p, 'Edit as text').click();
    await area.fill(yaml.replace('    tier: read', '   tier: read')); // one space too few
    if (await form.getByLabel('Format').isEnabled()) problems.push('changing the format would drop the text');
    await button(form, 'Save to draft').click();
    await alert(`cannot read line ${lineWith(yaml, 'tier: read')}:`);
    for (let i = 0; i < 3; i++) await p.keyboard.press('Escape'); // a browser closes at the second one unless the page is careful
    await alert('Your text is not saved');
    if (!(await area.inputValue()).includes('\n   tier: read')) problems.push('Escape drops the text');
    // 1.9 would become 1. The gateway refuses it, and the line is marked.
    await area.fill(yaml.replace('per_day_amount: 250', 'per_day_amount: 1.9'));
    await button(form, 'Save to draft').click();
    await alert(`line ${lineWith(yaml, 'per_day_amount: 250')}: 1.9 would be read as another value`);
    const marked = await area.evaluate((a) => a.value.slice(a.selectionStart, a.selectionEnd));
    if (marked.trim() !== 'per_day_amount: 1.9') problems.push(`the wrong line is marked: "${marked}" in ${JSON.stringify(await area.evaluate((a) => [a.selectionStart, a.selectionEnd, a.value.length]))} after ${await form.getByRole('alert').textContent()}`);
    await area.fill(yaml.replace('per_day_amount: 250', 'per_day_amount: 255  # a comment'));
    await saveText();
    await diff.getByText('255').waitFor();

    await button(p, 'Edit as text').click();
    await form.getByLabel('Format').selectOption('JSON');
    const before = await area.inputValue();
    await area.fill(before.replace('"per_day_amount": 255,', '"per_day_amount": 255'));
    await button(form, 'Save to draft').click();
    await alert(`Look at line ${lineWith(before, '"per_day_amount": 255') + 1},`); // the line after the missing comma
    // What only the gateway knows comes back as its own words, and the text stays.
    const wrong = before.replace('"amount_param": "quantity"', '"amount_param": "nothing"');
    await area.fill(wrong);
    await button(form, 'Save to draft').click();
    await alert('naming an integer param');
    if ((await area.inputValue()) !== wrong) problems.push('the text is lost after a mistake');

    // Text that YAML would read as something else comes back as it was.
    const odd = ['yes', 'null', '1.0', '2027-01-01', '# no comment', 'a: b', '- dash', '"quoted" and \'single\'', 'two\nlines\tand a tab', ' spaces ', '{x}', '*a &b !c %d @e `f`', 'é 漢字 🎮', '\\ back', '~', ''];
    const made = JSON.parse(before);
    made.tools[0].description = odd.join(' | ') + ' |';
    made.tools.push(...odd.slice(0, 15).map((text, n) => ({ name: `odd_${n}`, description: text, tier: 'read', http: { method: 'GET', url: '/odd' }, params: { pick: { type: 'string', enum: odd.slice(0, 15), optional: true } } })));
    await area.fill(JSON.stringify(made));
    await saveText();
    const draft = async () => (await (await p.request.get(`${P}/api/games/city/changes/${new URL(p.url().replace('#/', '')).searchParams.get('id')}`)).json()).manifest;
    const first = JSON.stringify(await draft());
    await button(p, 'Edit as text').click();
    await area.fill((await area.inputValue()) + '\n'); // the same content, written as YAML by the page
    await saveText();
    if (JSON.stringify(await draft()) !== first) problems.push('unusual text changed on its way through YAML');

    await button(p, 'Edit as text').click();
    await area.fill('# a comment\nversion: 1\ngame: tinycity\ntools:\n  - name: get_city_state\n    description: Look at the city.\n    tier: read\n    http: {method: GET, url: /api/v1/city}\n');
    await saveText();
    await p.locator('.diff').filter({ hasText: 'sell_resource' }).getByText('Removed').waitFor();
    await amountIsLive(p);
    await button(p, 'Discard').click();
    await button(form, 'Discard').click();
    await form.waitFor({ state: 'detached' });
  }

  // The team lead drafts a lower limit. A mistake is explained and nothing is lost.
  await lee.page.getByRole('link', { name: 'Changes', exact: true }).click();
  await lee.page.getByText('No drafts').waitFor();
  await button(lee.page, 'New draft').click();
  await lee.page.getByLabel('What changes?').fill('Lower the daily sell limit');
  await button(lee.page, 'Make draft').click();
  await lee.page.getByText('No difference.').waitFor();
  await button(lee.page, 'Edit sell_resource').click();
  const tool = lee.page.getByRole('dialog');
  await tool.getByLabel('Amount a day').fill('200');
  await tool.getByLabel('Input that holds the amount').fill('nothing');
  await button(tool, 'Save to draft').click();
  await tool.getByRole('alert').filter({ hasText: 'naming an integer param' }).waitFor();
  await tool.getByLabel('Input that holds the amount').fill('quantity');
  await lee.check('edit-tool');
  await button(tool, 'Save to draft').click();
  await tool.waitFor({ state: 'detached' });
  await lee.page.locator('.diff').filter({ hasText: 'Amount a day' }).waitFor();
  await lee.page.getByText('Your role cannot publish').waitFor();
  if (await button(lee.page, 'Publish').count()) problems.push('lee can publish');
  await lee.check('draft');

  // What a draft's limits would have refused. This one changes only an amount, which is not covered.
  {
    const past = (p) => p.locator('section').filter({ hasText: 'What these limits would have refused' });
    const p = lee.page;
    const draftOne = p.url();
    await button(p, 'Check past calls').click();
    await past(p).getByText('does not change the calls a day').waitFor();
    await past(p).getByText('Not covered: the new amount a day of sell_resource').waitFor();
    await lee.check('past-calls-nothing');

    await p.getByRole('link', { name: 'Changes', exact: true }).click();
    await button(p, 'New draft').click();
    await p.getByLabel('What changes?').fill('Look less often');
    await button(p, 'Make draft').click();
    await button(p, 'Edit get_city_state').click();
    await p.getByRole('dialog').getByLabel('Seconds between calls').fill('3600');
    await button(p.getByRole('dialog'), 'Save to draft').click();
    await p.getByRole('dialog').waitFor({ state: 'detached' });
    await past(p).getByLabel('Recorded calls of').focus(); // with the keyboard alone
    await p.keyboard.press('Tab');
    await p.keyboard.press('Enter');
    await past(p).getByText('These limits would have refused calls of 1 player.').waitFor();
    await past(p).getByText('1 of 3 calls, from 1 of 2 players').waitFor();
    await past(p).getByText('The amount a day is not covered').waitFor();
    await lee.check('past-calls');

    // An answer that covers only a part, with calls that the old limits refused and tools left out.
    const real = await (await p.request.get(`${P}/api/games/city/changes/${new URL(p.url().replace('#/', '')).searchParams.get('id')}/preview?days=7`)).json();
    const answer = (more) => p.route('**/preview?*', (r) => r.fulfill({ json: { ...real, ...more } }));
    const one = (name, more) => ({ name, calls: 0, players: 0, refused_cooldown: 0, refused_day: 0, players_refused: 0, refused_before: 0, ...more });
    await answer({
      complete: false, stopped: 'time', players_refused: 1312,
      tools: [one('collect_taxes', { calls: 1234567, players: 45210, refused_cooldown: 4100, refused_day: 212, players_refused: 1312, refused_before: 98123 }), one('a_tool_with_a_very_long_name_that_somebody_really_wrote_once_ever', { refused_before: 1 })],
      not_covered: [{ tool: 'sell_resource', why: 'amount' }, { tool: 'trade', why: 'too_many' }],
    });
    await button(p, 'Check past calls').click();
    await past(p).getByText('Only a part of the period.').waitFor();
    await past(p).getByText('at least 1,312 players').waitFor();
    await past(p).getByText('98,123 calls that the limits of that time refused').waitFor();
    await past(p).getByText('Not checked: trade').waitFor();
    await lee.check('past-calls-part');
    await p.unrouteAll();
    await answer({ first_call: null, players_refused: 0, tools: [one('get_city_state')] });
    await button(p, 'Check past calls').click();
    await past(p).getByText('No recorded calls of these tools').waitFor();
    await p.unrouteAll();
    await answer({ rev: real.rev + 1 }); // somebody saved the draft meanwhile
    await button(p, 'Check past calls').click();
    await past(p).getByRole('alert').filter({ hasText: 'changed meanwhile' }).waitFor();
    if (await past(p).locator('.diff').count()) problems.push('numbers for another draft are shown');
    await p.unrouteAll();
    await button(p, 'Discard').click();
    await button(p.getByRole('dialog'), 'Discard').click();
    await p.getByText('Look less often').waitFor({ state: 'detached' });

    // An old gateway does not know this. The draft can still be published, which the next steps do.
    await ada.page.goto(draftOne);
    await ada.page.route('**/preview?*', (r) => r.fulfill({ status: 404, json: { error: 'not_available' } }));
    await button(ada.page, 'Check past calls').click();
    await past(ada.page).getByText('This gateway is too old to show this. You can still publish.').waitFor();
    if (!(await button(ada.page, 'Publish').isEnabled())) problems.push('an old gateway blocks publishing');
    await ada.check('past-calls-old-gateway');
    await ada.page.unrouteAll();
  }

  // The admin publishes it and rolls it back, with no command line.
  const amount = async (text) => {
    await ada.page.goto(P + '/#/games/city/tools');
    await ada.page.getByRole('row').filter({ hasText: 'sell_resource' }).getByText(text).waitFor();
  };
  await ada.page.goto(P + '/#/games/city/changes');
  await ada.page.getByRole('link', { name: 'Lower the daily sell limit' }).click();
  await button(ada.page, 'Publish').click();
  await ada.check('publish');
  await button(ada.page.getByRole('dialog'), 'Publish').click();
  await button(ada.page, 'Roll back to version 1').waitFor();
  await ada.check('changes');
  await ada.page.setViewportSize({ width: 390, height: 844 });
  const roll = await button(ada.page, 'Roll back to version 1').boundingBox();
  if (!roll || roll.x + roll.width > 390) problems.push('on a phone the Roll back button is off the screen');
  await ada.page.setViewportSize({ width: 1280, height: 800 });
  await amount('200 quantity a day');
  await ada.page.goto(P + '/#/games/city/version?id=1');
  await ada.page.locator('.diff').filter({ hasText: 'Amount a day' }).waitFor();
  await ada.check('version');
  const [saved] = await Promise.all([ada.page.waitForEvent('download'), ada.page.getByRole('link', { name: 'Download' }).click()]);
  await saved.saveAs('/tmp/tools.json');
  await button(ada.page, 'Roll back to this version').click();
  await button(ada.page.getByRole('dialog'), 'Roll back').click();
  await ada.page.getByRole('heading', { name: 'Version 1 Live' }).waitFor();
  await amount('300 quantity a day');

  // With a second person needed, the admin's own upload cannot be published by the admin.
  await ada.page.goto(P + '/#/games');
  await button(ada.page, 'Edit Tiny City').click();
  await ada.page.getByLabel('A second person must publish changes').check();
  await button(ada.page, 'Save').click();
  await ada.page.getByRole('dialog').waitFor({ state: 'detached' });
  await ada.page.goto(P + '/#/games/city/changes');
  await button(ada.page, 'Upload a file').click();
  await ada.page.getByLabel('What changes?').fill('From a file');
  const { tools, ...rest } = JSON.parse(await readFile('/tmp/tools.json', 'utf8'));
  await writeFile('/tmp/tools.json', JSON.stringify({ ...rest, tools: tools.filter((t) => t.name !== 'sell_resource') }));
  await ada.page.getByLabel('Tools file', { exact: true }).setInputFiles('/tmp/tools.json');
  await ada.check('upload');
  await button(ada.page, 'Make draft').click();
  await ada.page.locator('.diff').filter({ hasText: 'Removed' }).waitFor();
  await ada.page.getByText('somebody else has to publish it').waitFor();
  if (await button(ada.page, 'Publish').count()) problems.push('ada can publish a draft of their own');
  await ada.check('draft-second-person');
  await button(ada.page, 'Discard').click();
  await button(ada.page.getByRole('dialog'), 'Discard').click();
  await ada.page.getByText('No drafts').waitFor();

  // The admin cuts an agent off. The other game has no relay and no players.
  await ada.page.goto(P + '/#/games/city/players');
  await button(ada.page, 'Cut off Helper of bob of bob').click();
  await button(ada.page.getByRole('dialog'), 'Cut off').click();
  await ada.page.getByRole('dialog').waitFor({ state: 'detached' });
  await ada.page.getByRole('cell', { name: 'Helper of bob', exact: true }).waitFor({ state: 'detached' });
  await ada.page.goto(P + '/#/games/arena/players');
  await ada.page.getByText('does not use the relay').waitFor();
  await ada.page.getByText('No player has linked an agent').waitFor();
  await ada.check('players-empty');
  await ada.page.goto(P + '/#/staff');

  await ada.page.reload();
  await ada.page.getByRole('row').filter({ hasText: 'lee@example.com' }).waitFor();
  await ada.check('staff');
  await ada.page.setViewportSize({ width: 390, height: 844 });
  const edit = await button(ada.page, 'Edit lee@example.com').boundingBox();
  if (!edit || edit.x + edit.width > 390) problems.push('on a phone the Edit button is off the screen');
  await ada.page.setViewportSize({ width: 1280, height: 800 });
  await button(ada.page, 'Edit lee@example.com').click();
  await ada.page.getByLabel('Block this person').check();
  await button(ada.page, 'Save').click();
  await ada.page.getByText('Blocked', { exact: true }).waitFor();
  await lee.page.reload();
  await lee.page.getByRole('link', { name: 'Sign in with your studio account' }).waitFor();

  // Open links: a new invite is listed without a reload, and removing it needs only the keyboard.
  await button(ada.page, 'Invite').click();
  await ada.page.getByLabel('Tiny City').selectOption('viewer');
  await button(ada.page, 'Create link').click();
  const unused = await ada.page.getByLabel('Invite link').inputValue();
  await button(ada.page, 'Done').click();
  const links = ada.page.getByRole('region', { name: 'Open links' });
  await links.getByText('Tiny City: Viewer').waitFor();
  if ((await ada.page.content()).includes(unused.split('/').pop())) problems.push('the staff page has the code of an open link');
  await ada.check('open-links');
  await ada.page.setViewportSize({ width: 390, height: 844 });
  const gone = ada.page.getByRole('button', { name: /^Remove the invite made by ada@example.com/ });
  const box = await gone.boundingBox();
  if (!box || box.x + box.width > 390) problems.push('on a phone the Remove button of a link is off the screen');
  await ada.page.setViewportSize({ width: 1280, height: 800 });
  await gone.focus();
  await ada.page.keyboard.press('Enter');
  await ada.page.getByRole('dialog').getByText('stops working at once').waitFor();
  await ada.check('remove-link');
  await button(ada.page.getByRole('dialog'), 'Remove link').focus();
  await ada.page.keyboard.press('Enter');
  await ada.page.getByText('The link is removed.').waitFor();
  await ada.page.getByText('No invite or reset link is waiting').waitFor();
  if ((await ada.page.evaluate(() => document.activeElement?.textContent)) !== 'Open links') problems.push('after removing a link the focus is lost');
  await lee.signIn(unused);
  await lee.page.getByRole('alert').filter({ hasText: 'used or has expired' }).waitFor();

  await ada.page.getByRole('link', { name: 'Log' }).click();
  await ada.page.getByText('Removed an invite link').waitFor();
  await ada.page.getByText('Invited a person').first().waitFor();
  await ada.check('log');
  await button(ada.page, 'Sign out').click();
  await ada.page.getByRole('link', { name: 'Sign in with your studio account' }).waitFor();

  await withoutProvider();
} catch (e) {
  problems.push(String(e));
  for (const [i, c] of browser.contexts().entries()) await c.pages()[0]?.screenshot({ path: `/out/failure-${i}.png` });
}
await browser.close();
for (const p of problems) console.error('PROBLEM', p);
process.exit(problems.length ? 1 : 0);
