// Breaks a page on purpose for each rule of ui-rules.mjs, and checks that the rule says so. A rule that finds nothing
// any more is worse than none.
import http from 'node:http';
import { chromium } from 'playwright';
import { uiProblems } from './ui-rules.mjs';

const good = `<!doctype html><html lang="en"><head><title>t</title><link rel="stylesheet" href="/a.css"></head><body>
  <div id="box"><link rel="stylesheet" href="/box.css"><p>first</p></div>
  <button id="b">Save</button> <a href="/x">a link in a text</a> <p id="p">Some words that fit.</p>
  <button id="i" aria-label="Copy"><svg viewBox="0 0 10 10"><path d="M0 0h9v9z"/></svg></button>
  <img id="img" src="/pic.svg" width="40" height="20" alt="">
  <div class="wide"><button id="far">In a part that scrolls</button></div><span class="sr">for screen readers only</span></body></html>`;
const css = `button{min-width:40px;min-height:30px} svg{width:16px;height:16px} .wide{width:100px;overflow-x:auto;white-space:nowrap} #far{margin-left:3000px}
  .sr{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}`;
const cases = [
  ['nothing', () => {}, ''],
  // What happened to the docs site: a script replaced the first code box, and the styles of all boxes went with it.
  ['the box that holds a style sheet is replaced', () => document.getElementById('box').replaceWith('diagram'), 'a style sheet is not in use: box.css'],
  ['a tiny button', () => { document.getElementById('b').style.cssText = 'min-width:0;min-height:0;width:16px;height:6px;padding:0;overflow:hidden;font-size:1px'; }, 'a control is smaller than 24 by 24 pixels: button#b'],
  ['an empty button', () => { document.getElementById('i').innerHTML = ''; }, 'a control shows nothing: button#i'],
  ['a button off the screen', () => { document.getElementById('b').style.cssText = 'position:absolute;left:5000px'; }, 'a control is off the screen: button#b'],
  ['a button under something', () => { const d = document.createElement('div'); d.id = 'veil'; d.style.cssText = 'position:fixed;inset:0;background:#fff'; document.body.append(d); }, 'a control is covered: button#b "Save" under div#veil'],
  ['text that is cut off', () => { document.getElementById('p').style.cssText = 'width:40px;height:20px;overflow:hidden'; }, 'text is cut off: p#p'],
  ['a picture out of shape', () => { document.getElementById('img').style.cssText = 'width:40px;height:200px'; }, 'a picture is out of shape: /pic.svg'],
  ['an icon without its size', () => { document.querySelector('#i svg').style.cssText = 'width:300px;height:150px'; }, 'an icon is too large: button#i'],
  ['a page that is too wide', () => { document.getElementById('p').style.width = '4000px'; }, 'the page scrolls sideways'],
];
const files = { '/': ['text/html', good], '/a.css': ['text/css', css], '/box.css': ['text/css', '#box{color:#333}'], '/pic.svg': ['image/svg+xml', '<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20"><rect width="40" height="20"/></svg>'] };
const server = http.createServer((q, r) => { const [type, body] = files[q.url] ?? ['text/plain', '']; r.writeHead(files[q.url] ? 200 : 404, { 'content-type': type }); r.end(body); }).listen(0);
await new Promise((ok) => server.once('listening', ok));
const browser = await chromium.launch();
const page = await browser.newPage();
let bad = 0;
for (const [what, damage, want] of cases) {
  await page.goto(`http://127.0.0.1:${server.address().port}/`);
  await page.evaluate(damage);
  const got = await uiProblems(page);
  if (want ? !got.some((g) => g.startsWith(want)) : got.length) {
    bad++;
    console.log(`ui-rules: ${what}: want "${want || 'no problem'}", got ${JSON.stringify(got)}`);
  }
}
await browser.close();
server.close();
if (bad) process.exit(1);
console.log(`ui-rules: each of the ${cases.length - 1} kinds of damage is found`);
