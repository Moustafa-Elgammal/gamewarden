// Looks at every page of the built site like a visitor: the rules of ui-rules.mjs, the code boxes with a press on each
// copy button, and the search, the theme, the menu and the tabs. Run by `make site-ui`.
//   node ui.mjs [part of a page's address]     only these pages, without the last part
import fs from 'node:fs';
import path from 'node:path';
import { chromium } from 'playwright';
import { BASE, DIST, origin, OUT, server } from './serve.mjs';
import { uiProblems } from './ui-rules.mjs';

// The button that empties the search field comes from Pagefind, which hides its word behind an icon.
const wrongOn = (page) => uiProblems(page, { ignore: '.pagefind-ui__search-clear' });

const only = process.argv[2] ?? '';
const pages = fs.readdirSync(DIST, { recursive: true }).map(String).filter((f) => path.basename(f) === 'index.html')
  .map((f) => `/${path.dirname(f)}/`.replace('/./', '/')).filter((p) => p.includes(only)).sort();
if (!pages.length) { console.error(`ui: no page has ${only} in its address`); process.exit(2); }
// A wide window and a phone. Colors and contrast in both themes are the work of audit.mjs.
const VIEWS = [{ name: 'wide', viewport: { width: 1280, height: 900 }, colorScheme: 'light' }, { name: 'phone', viewport: { width: 390, height: 844 }, colorScheme: 'dark' }];

const browser = await chromium.launch();
const problems = [];
let buttons = 0;
fs.mkdirSync(OUT, { recursive: true });

/** Every code box has a frame, and a copy button in its upper right corner that copies the code and says so. */
async function codeBoxes(page) {
  const found = [];
  const boxes = page.locator('.expressive-code');
  for (let i = 0; i < (await boxes.count()); i++) {
    const at = boxes.nth(i);
    if (!(await at.isVisible())) continue; // in a tab that is not open
    const box = await at.evaluate(async (e) => {
      const frame = e.querySelector('.frame');
      const pre = frame.querySelector('pre');
      const button = frame.querySelector('.copy button');
      button.scrollIntoView({ block: 'center', behavior: 'instant' });
      const f = frame.getBoundingClientRect();
      const b = button.getBoundingClientRect();
      const s = getComputedStyle(pre);
      const wrong = [];
      if (!parseFloat(s.borderTopWidth) && !parseFloat(s.borderBottomWidth)) wrong.push('has no frame');
      if (s.backgroundColor === 'rgba(0, 0, 0, 0)' || s.backgroundColor === getComputedStyle(document.body).backgroundColor) wrong.push('has no background of its own');
      if (!/mono|menlo|consolas|courier/i.test(getComputedStyle(pre.querySelector('code')).fontFamily)) wrong.push('is not in a code font');
      if (b.width < 24 || b.height < 24) wrong.push(`has a copy button of ${Math.round(b.width)} by ${Math.round(b.height)} pixels`);
      if (b.right > f.right + 1 || b.right < f.right - 40 || b.top < f.top - 1 || b.top > f.top + 70) wrong.push('has its copy button out of place');
      const says = [...frame.querySelectorAll('.copy .feedback')].filter((n) => getComputedStyle(n).opacity !== '0');
      if (says.length) wrong.push('says "Copied!" before anybody copied');
      return { wrong, code: [...pre.querySelectorAll('.ec-line')].map((l) => l.textContent.replace(/\n$/, '')) };
    });
    const where = `code box ${i + 1} (${box.code.find((l) => l.trim())?.trim().slice(0, 30)})`;
    found.push(...box.wrong.map((w) => `${where} ${w}`));
    if (box.wrong.length) continue;
    await page.evaluate(() => { window.copied = 'nothing was copied'; });
    await at.hover();
    await at.locator('.copy button').click({ timeout: 3000 }).catch(() => found.push(`${where} has a copy button that cannot be pressed`));
    const shown = await at.locator('.copy .feedback').first().waitFor({ state: 'visible', timeout: 2000 }).then(() => true, () => false);
    if (!shown) found.push(`${where} does not say that it was copied`);
    // In a terminal box the comments are left out on purpose.
    const got = (await page.evaluate(() => window.copied)).replace(/\n$/, '').split('\n').map((l) => l.trimEnd());
    const lines = box.code.map((l) => l.trimEnd());
    const first = lines.find((l) => l.trim() && !l.trim().startsWith('#')) ?? lines.find((l) => l.trim());
    if (!got.includes(first) || got.some((l) => !lines.includes(l))) found.push(`${where} copies something else: ${JSON.stringify(got.join('\n').slice(0, 60))}`);
    buttons++;
  }
  return found;
}

async function look(view, p) {
  const context = await browser.newContext({ ...view, reducedMotion: 'reduce' });
  // All pages of a browser share one clipboard, and they run side by side, so each gets its own.
  await context.addInitScript(() => { Object.defineProperty(navigator, 'clipboard', { value: { writeText: async (text) => { window.copied = text; } } }); });
  const page = await context.newPage();
  const found = [];
  page.on('pageerror', (e) => found.push(`page error: ${e.message}`));
  await page.goto(`${origin}${BASE}${p}`, { waitUntil: 'load' });
  if (await page.locator('pre.mermaid, pre[data-language="mermaid"]').count()) {
    await page.waitForFunction(() => !document.querySelector('pre[data-language="mermaid"]') && [...document.querySelectorAll('pre.mermaid')].every((d) => d.querySelector('svg')), null, { timeout: 15000 })
      .catch(() => found.push('a diagram is not drawn'));
  }
  // Pictures wait until somebody scrolls to them. Here all of them are wanted.
  await page.evaluate(() => Promise.all([...document.images].map((i) => { i.loading = 'eager'; return i.decode().catch(() => {}); })));
  found.push(...(await wrongOn(page)));
  if (view.name === 'wide') found.push(...(await codeBoxes(page)));
  if (found.length) await page.screenshot({ path: path.join(OUT, `ui-${view.name}${p.replaceAll('/', '-')}.png`), fullPage: true });
  problems.push(...found.map((f) => `${p} ${view.name}: ${f}`));
  await context.close();
}

/** One step that a visitor takes. It says what did not work in words. */
async function step(what, run) {
  await run().catch((e) => problems.push(`${what}: ${String(e.message).split('\n')[0]}`));
}
const must = (ok, text) => { if (!ok) throw new Error(text); };

async function use() {
  for (const view of VIEWS) {
    const page = await (await browser.newContext({ ...view, reducedMotion: 'reduce' })).newPage();
    page.setDefaultTimeout(5000);
    const phone = view.name === 'phone';
    await page.goto(`${origin}${BASE}/guides/04-link-a-player/`);
    await step(`search, ${view.name}`, async () => {
      await page.getByRole('button', { name: /search/i }).first().click();
      const dialog = page.getByRole('dialog');
      await dialog.getByRole('textbox').or(dialog.getByRole('searchbox')).first().fill('kill switch');
      await dialog.locator('a[href*="/gamewarden/"]').first().waitFor();
      must(!(await wrongOn(page)).length, `the results: ${(await wrongOn(page)).join('; ')}`);
      await page.keyboard.press('Escape');
      await dialog.first().waitFor({ state: 'hidden' });
    });
    if (phone) {
      await step('menu, phone', async () => {
        const menu = page.getByRole('button', { name: /menu/i }).first();
        const link = page.locator('nav.sidebar a[href*="/guides/"]:visible').first();
        must(!(await link.isVisible()), 'it is open from the start');
        await menu.click();
        await link.waitFor();
        must(!(await wrongOn(page)).length, `open: ${(await wrongOn(page)).join('; ')}`);
        await menu.click();
        await page.waitForFunction(() => ![...document.querySelectorAll('nav.sidebar a')].some((a) => a.checkVisibility({ visibilityProperty: true })));
      });
    }
    await step(`theme, ${view.name}`, async () => {
      if (phone) await page.getByRole('button', { name: /menu/i }).first().click();
      const select = page.locator('starlight-theme-select select:visible').first();
      const colors = [];
      for (const theme of ['dark', 'light']) {
        await select.selectOption(theme);
        must((await page.evaluate(() => document.documentElement.dataset.theme)) === theme, `${theme} does nothing`);
        colors.push(await page.evaluate(() => getComputedStyle(document.body).backgroundColor));
      }
      must(colors[0] !== colors[1], 'light and dark have the same background');
      await page.reload();
      must((await page.evaluate(() => document.documentElement.dataset.theme)) === 'light', 'the choice is forgotten');
    });
    await page.context().close();
  }
  // Every set of tabs: each tab shows its own part, and only that.
  const page = await browser.newPage({ viewport: VIEWS[0].viewport });
  for (const p of pages.filter((p) => fs.readFileSync(path.join(DIST, p, 'index.html'), 'utf8').includes('role="tablist"'))) {
    await page.goto(`${origin}${BASE}${p}`);
    await step(`${p} tabs`, async () => {
      for (const list of await page.getByRole('tablist').all()) {
        for (const tab of await list.getByRole('tab').all()) {
          await tab.click();
          const panel = page.locator(`[id="${(await tab.getAttribute('href') ?? '#' + (await tab.getAttribute('aria-controls'))).slice(1)}"]`);
          must(await panel.isVisible(), `${await tab.innerText()} shows nothing`);
          must((await wrongOn(page)).length === 0, `${await tab.innerText()}: ${(await wrongOn(page)).join('; ')}`);
        }
      }
    });
  }
}

const jobs = pages.flatMap((p) => VIEWS.map((v) => [v, p]));
await Promise.all(Array.from({ length: 4 }, async () => { while (jobs.length) await look(...jobs.shift()); }));
if (!only) await use();
await browser.close();
server.close();
if (problems.length) {
  console.log(`ui: ${problems.length} problem(s). Pictures are in ${OUT}.\n${problems.sort().map((p) => '  - ' + p).join('\n')}`);
  process.exit(1);
}
console.log(`ui: ${pages.length} pages look right, wide and on a phone. ${buttons} copy buttons work${only ? '' : ', and so do the search, the theme, the menu and the tabs'}.`);
