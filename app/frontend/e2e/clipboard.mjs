// ターミナルで選択するとコピーされ、右クリックで貼り付けられることを確かめる。
// PC のクリップボードを書き換えないよう、window.runtime のクリップボードの関数だけ差し替える
//   node e2e/clipboard.mjs
import { chromium } from 'playwright-core';
import path from 'node:path';

const OUT = path.join(import.meta.dirname, 'out');
const results = [];
const ok = (name, cond, extra = '') => results.push(`${cond ? 'OK ' : 'NG '} ${name}${extra ? '  ' + extra : ''}`);
const errors = [];
const waitFor = async (fn, ms = 8000) => { for (let t = 0; t < ms; t += 200) { if (await fn().catch(() => false)) return true; await new Promise(r => setTimeout(r, 200)); } return false; };

const browser = await chromium.launch({ channel: 'chrome' });
const page = await browser.newPage({ viewport: { width: 1440, height: 900 } });
page.on('pageerror', e => { if (!e.stack.includes('/wails/ipc.js')) errors.push('pageerror ' + e.stack); });
const T = '[data-terminal]';
const text = () => page.$eval(`${T} .xterm-rows`, e => [...e.children].map(r => r.textContent).join('\n'));
const clip = () => page.evaluate(() => window.__clip);
// 文字で始まる行を探し、その行の左端と高さの中央と1文字の幅を返す
const cell = async (needle) => page.evaluate(([sel, needle]) => {
  const line = [...document.querySelector(`${sel} .xterm-rows`).children].findLast(r => r.textContent.startsWith(needle));
  const range = document.createRange();
  range.selectNodeContents(line);
  const box = range.getBoundingClientRect();
  return { x: box.left, y: box.top + box.height / 2, w: box.width / line.textContent.length };
}, [T, needle]);
try {
  await page.goto('http://localhost:34115');
  await page.evaluate(async () => { for (const s of await window.go.main.App.Servers()) await window.go.main.App.Disconnect(s.id); });
  await page.reload();
  await page.waitForSelector('text=サーバーに接続');
  await page.evaluate(() => {
    window.__clip = 'PASTED-$((40+2))';
    window.runtime.ClipboardSetText = t => { window.__clip = t; return Promise.resolve(true); };
    window.runtime.ClipboardGetText = () => Promise.resolve(window.__clip);
  });
  await page.click('section button:has-text("testserver")');
  await page.fill('[role=dialog] input[type=password]', 'drag');
  await page.click('[role=dialog] button:has-text("接続")');
  await page.waitForSelector('[role=dialog] button:has-text("開く")', { timeout: 10000 });
  await page.click('[role=dialog] button:has-text("開く")');
  await waitFor(async () => (await text()).includes('$'));
  await page.click(`${T} .xterm-screen`);
  await page.keyboard.type('clear; echo SELECTME-OK\n');
  await waitFor(async () => (await text()).includes('\nSELECTME-OK'));

  const before = await clip();
  const a = await cell('SELECTME-OK');
  await page.mouse.move(a.x + a.w * 0.5, a.y);
  await page.mouse.down();
  await page.mouse.move(a.x + a.w * 4.5, a.y, { steps: 4 });
  ok('ドラッグの途中ではコピーしない', await clip() === before);
  await page.mouse.move(a.x + a.w * 11.5, a.y, { steps: 4 });
  await page.mouse.up();
  ok('ドラッグで選択するとコピーする', await waitFor(async () => await clip() === 'SELECTME-OK'), await clip());

  await page.mouse.dblclick(a.x + a.w * 2.5, a.y);
  ok('ダブルクリックで選択してもコピーする', await waitFor(async () => (await clip()).startsWith('SELECTME')), await clip());
  await page.screenshot({ path: `${OUT}/clipboard-select.png` });

  await page.evaluate(() => { window.__clip = 'echo RIGHT-$((40+2))'; });
  await page.mouse.click(a.x + a.w * 30, a.y, { button: 'right' });
  ok('右クリックで貼り付ける', await waitFor(async () => (await text()).includes('echo RIGHT-$((40+2))')), (await text()).split('\n').find(l => l.includes('RIGHT')) ?? '');
  ok('貼り付けは改行を足さない', !(await text()).includes('\nRIGHT-42'));
  await page.keyboard.press('Enter');
  ok('貼り付けたあと、そのままキーボードで打てる', await waitFor(async () => (await text()).includes('\nRIGHT-42')));
  ok('貼り付けで選択が消えても、クリップボードは変えない', await clip() === 'echo RIGHT-$((40+2))', await clip());

  await page.evaluate(() => { window.__clip = ''; });
  const textBefore = await text();
  await page.mouse.click(a.x + a.w * 30, a.y, { button: 'right' });
  await new Promise(r => setTimeout(r, 400));
  ok('クリップボードが空なら何も送らない', await text() === textBefore);

  // アプリがマウスを受け取っている間 (ESC[?1000h)
  await page.evaluate(() => { window.__clip = 'MOUSE-PASTE'; });
  await page.click(`${T} .xterm-screen`);
  await page.keyboard.type("clear; printf '\\033[?1000h'; cat > /dev/null\n");
  await new Promise(r => setTimeout(r, 600));
  const m = await page.$eval(`${T} .xterm-screen`, e => { const b = e.getBoundingClientRect(); return { x: b.left + b.width / 2, y: b.top + b.height / 2 }; });
  await page.mouse.click(m.x, m.y, { button: 'right' });
  await new Promise(r => setTimeout(r, 400));
  ok('アプリがマウスを受け取っている間は、右クリックで貼り付けない', !(await text()).includes('MOUSE-PASTE'));
  await page.keyboard.down('Shift');
  await page.mouse.click(m.x, m.y, { button: 'right' });
  await page.keyboard.up('Shift');
  ok('その間も Shift を押した右クリックなら貼り付ける', await waitFor(async () => (await text()).includes('MOUSE-PASTE')));
  await page.screenshot({ path: `${OUT}/clipboard-mouse.png` });
  await page.keyboard.press('Control+C');
  await page.keyboard.type("printf '\\033[?1000l'; clear\n");

  // デスクトップのウィンドウのターミナルも同じ
  await page.click('button[title="新しいターミナル"]');
  await page.waitForSelector('[data-win]:has-text("ターミナル 1")', { timeout: 5000 });
  const W = '[data-win]:has-text("ターミナル 1")';
  await waitFor(async () => (await page.$eval(`${W} .xterm-rows`, e => e.textContent)).includes('$'), 15000);
  await page.click(`${W} .xterm-screen`);
  await page.keyboard.type('clear; echo WINDOW-OK\n');
  const winText = () => page.$eval(`${W} .xterm-rows`, e => [...e.children].map(r => r.textContent).join('\n'));
  await waitFor(async () => (await winText()).includes('\nWINDOW-OK'));
  const w = await page.evaluate(sel => {
    const line = [...document.querySelector(`${sel} .xterm-rows`).children].findLast(r => r.textContent.startsWith('WINDOW-OK'));
    const range = document.createRange();
    range.selectNodeContents(line);
    const box = range.getBoundingClientRect();
    return { x: box.left, y: box.top + box.height / 2, w: box.width / line.textContent.length };
  }, '[data-win] ');
  await page.mouse.dblclick(w.x + w.w * 2.5, w.y);
  ok('ウィンドウのターミナルでも選択でコピーする', await waitFor(async () => (await clip()).startsWith('WINDOW')), await clip());
  await page.evaluate(() => { window.__clip = 'echo WIN-$((40+2))'; });
  await page.mouse.click(w.x + w.w * 20, w.y, { button: 'right' });
  ok('ウィンドウのターミナルでも右クリックで貼り付ける', await waitFor(async () => (await winText()).includes('echo WIN-$((40+2))')));
  await page.keyboard.press('Enter');
  ok('貼り付けた内容がそのウィンドウで動く', await waitFor(async () => (await winText()).includes('\nWIN-42')));
  ok('下のターミナルには入らない', !(await text()).includes('WIN-'));
  await page.screenshot({ path: `${OUT}/clipboard-window.png` });
} catch (e) {
  results.push('止まった: ' + e.message.split('\n')[0]);
  await page.screenshot({ path: `${OUT}/clipboard-fail.png` }).catch(() => {});
}
console.log(results.join('\n'));
console.log(errors.length ? errors.join('\n') : 'ページのエラーなし');
await browser.close().catch(() => {});
process.exit(0);
