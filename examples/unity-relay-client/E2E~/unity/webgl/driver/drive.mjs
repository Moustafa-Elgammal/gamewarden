// Browser driver for E2E~/unity/webgl.sh, run in the `browser` container (headless Chromium).
// Opens the WebGL page, waits until the Basic sample has started, then waits for the test
// script to play the agent (it touches /state/agent-done), tells the player to finish, records
// the wood the player saw, and closes the page. The player's console goes to /state/console.log.
import { chromium } from "playwright";
import { appendFileSync, existsSync, writeFileSync } from "node:fs";

const PAGE = process.env.PAGE_URL;
const STATE = "/state";
const log = (line) => appendFileSync(`${STATE}/console.log`, line + "\n");
const lines = [];
const errors = [];

function waitFor(pred, what, ms) {
  return new Promise((resolve, reject) => {
    const until = Date.now() + ms;
    const tick = () => {
      const hit = pred();
      if (hit) return resolve(hit);
      if (Date.now() > until) return reject(new Error(`timed out waiting for ${what}`));
      setTimeout(tick, 250);
    };
    tick();
  });
}
const seen = (prefix) => () => lines.find((l) => l.startsWith(prefix));

const browser = await chromium.launch({
  // Software WebGL: the container has no GPU.
  args: ["--use-angle=swiftshader", "--enable-unsafe-swiftshader", "--ignore-gpu-blocklist"],
});
let code = 0;
try {
  const page = await browser.newPage();
  page.on("console", (m) => {
    const text = m.text();
    lines.push(text);
    log(`${m.type()}: ${text}`);
    if (/^\[(boot|relay|page)\]/.test(text)) console.log(text);
    if (m.type() === "error") errors.push(text);
  });
  page.on("pageerror", (e) => {
    errors.push(String(e));
    log(`pageerror: ${e}`);
    console.log(`pageerror: ${e}`);
  });
  console.log(`[driver] ${await browser.version()} opens ${PAGE.split("?")[0]}`);
  await page.goto(PAGE);
  await waitFor(seen("[page] unity loaded"), "the player to load", 180_000);
  await waitFor(seen("[boot] started"), "the sample to start", 60_000);
  console.log(`[driver] page origin ${await page.evaluate(() => location.origin)}`);
  writeFileSync(`${STATE}/page-started`, "1");

  await waitFor(() => existsSync(`${STATE}/agent-done`), "the agent's calls", 300_000);
  await page.evaluate(() => window.unityInstance.SendMessage("bootstrap", "AgentDone", ""));
  const wood = await waitFor(seen("[boot] wood="), "the wood", 30_000);
  writeFileSync(`${STATE}/wood`, wood.slice("[boot] wood=".length));
  await waitFor(seen("[boot] done"), "the bye", 30_000);
  await page.close();
} catch (e) {
  console.log(`[driver] FAIL: ${e.message}`);
  code = 1;
} finally {
  await browser.close();
}
writeFileSync(`${STATE}/errors`, errors.join("\n"));
process.exit(code);
