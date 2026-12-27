// End-to-end check in a real browser: runs the built binary, drives it with
// OSC and the web pages, kills it mid-show and checks everything recovers.
//   go build -o backstage-relay . && node e2e/run.js [screenshot-dir]
const { chromium } = require('playwright');
const { spawn, execFileSync } = require('child_process');
const fs = require('fs'), os = require('os'), path = require('path');

const BIN = path.resolve(__dirname, '..', 'backstage-relay');
const SHOTS = process.argv[2] || '';
const HTTP = 17480, OSC = 17400, URL = `http://127.0.0.1:${HTTP}`;
const data = fs.mkdtempSync(path.join(os.tmpdir(), 'relay-e2e-'));
let proc = null, failures = 0;

function start() {
  proc = spawn(BIN, ['-http', `127.0.0.1:${HTTP}`, '-osc', `127.0.0.1:${OSC}`, '-data', data], { stdio: 'ignore' });
}
const sleep = ms => new Promise(r => setTimeout(r, ms));
async function waitUp() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(URL + '/healthz')).ok) return; } catch (e) {}
    await sleep(50);
  }
  throw new Error('relay did not start');
}
const osc = (...a) => execFileSync(BIN, ['send', '-to', `127.0.0.1:${OSC}`, ...a.map(String)]);
function check(name, ok, detail) {
  console.log((ok ? 'ok   ' : 'FAIL ') + name + (ok || !detail ? '' : ' — ' + detail));
  if (!ok) failures++;
}
const shot = async (page, name) => { if (SHOTS) await page.screenshot({ path: path.join(SHOTS, name + '.png') }); };
const text = (page, k) => page.locator(`.relay-${k} .relay-txt`).first().textContent();
const shown = (page, k) => page.locator(`.relay-${k}`).first().evaluate(e => e.classList.contains('relay-on'));
async function until(fn, ms = 5000) {
  const end = Date.now() + ms;
  for (;;) {
    try { if (await fn()) return true; } catch (e) {}
    if (Date.now() > end) return false;
    await sleep(50);
  }
}

(async () => {
  start(); await waitUp();
  const browser = await chromium.launch();
  const errors = [];
  const ctx = await browser.newContext({ viewport: { width: 1920, height: 1080 } });
  const overlay = await ctx.newPage();
  overlay.on('pageerror', e => errors.push('overlay: ' + e.message));
  await overlay.goto(URL + '/overlay');

  // Show data through the API, as the Show data page would save it.
  await fetch(URL + '/api/show', { method: 'PUT', body: JSON.stringify({
    title: 'Oliver!', lastPage: 98,
    scenes: [{ act: 1, scene: '1', name: 'The Workhouse', page: 1 }, { act: 2, scene: '3', name: "Thieves' Kitchen", page: 10 }, { act: 2, scene: '4', page: 16 }],
    pages: { 20: 'Quick change stage left' } }) });

  osc('/relay/page/set', 14);
  check('overlay shows page set by OSC', await until(async () => await text(overlay, 'page') === '14'));
  check('status line', await text(overlay, 'line') === 'Page 14, Scene 3, Act 2. Two pages to Scene 4.', await text(overlay, 'line'));
  check('scene text', (await text(overlay, 'scene')).includes("Thieves' Kitchen"));
  osc('/relay/clock/start');
  await overlay.evaluate(() => { document.body.style.background = '#456'; }); // stand-in for the camera
  await sleep(1300);
  check('act clock runs', /^0:0[1-9]$/.test(await text(overlay, 'actClock')), await text(overlay, 'actClock'));
  await shot(overlay, '1-live');

  osc('/relay/page/next'); await sleep(300); osc('/relay/page/next');
  check('page/next twice', await until(async () => await text(overlay, 'page') === '16'));
  osc('/relay/page/set', 20);
  check('per-page message', await until(async () => await text(overlay, 'line') === 'Quick change stage left'));

  osc('/relay/message', 'Beginners to the stage, please');
  check('message shows', await until(() => shown(overlay, 'message')));
  await sleep(400); await shot(overlay, '2-message');
  osc('/relay/message/clear');
  check('message clears', await until(async () => !(await shown(overlay, 'message'))));
  osc('/relay/message', 'Brief', 1);
  await until(() => shown(overlay, 'message'));
  check('timed message expires', await until(async () => !(await shown(overlay, 'message')), 4000));

  osc('/relay/pause', 'Technical rehearsal');
  check('paused: label on, page off', await until(async () => (await shown(overlay, 'pause')) && !(await shown(overlay, 'page'))));
  await sleep(400); await shot(overlay, '3-paused');
  osc('/relay/cover');
  check('covered: card on', await until(() => overlay.locator('.relay-cover').evaluate(e => e.classList.contains('relay-on'))));
  await sleep(400); await shot(overlay, '4-covered');
  osc('/relay/hide');
  check('hidden: nothing on', await until(async () => await overlay.locator('.relay-on').count() === 0));
  osc('/relay/qr', 'on');
  check('qr shows even when hidden', await until(() => shown(overlay, 'qr')));
  check('qr image loaded', await until(() => overlay.locator('.relay-qr img').evaluate(i => i.naturalWidth > 0)));
  osc('/relay/live'); await sleep(400); await shot(overlay, '5-qr');
  osc('/relay/qr', 'off');

  // Transparent background (what OBS composites over the camera).
  const bg = await overlay.evaluate(() => { document.body.style.background = ''; return getComputedStyle(document.body).backgroundColor; });
  check('overlay background is transparent', bg === 'rgba(0, 0, 0, 0)', bg);

  // Crash and restart: state comes back and the overlay reconnects unaided.
  osc('/relay/page/set', 31);
  await until(async () => await text(overlay, 'page') === '31');
  await sleep(300); // let the save land, as it would between page turns
  proc.kill('SIGKILL');
  check('overlay dims when the app is gone', await until(() => overlay.locator('.relay-stage').evaluate(e => e.classList.contains('relay-stale')), 15000));
  await overlay.evaluate(() => { document.body.style.background = '#456'; });
  await shot(overlay, '6-stale');
  check('page number still shown while dimmed', await text(overlay, 'page') === '31');
  start(); await waitUp();
  check('overlay recovers after restart', await until(() => overlay.locator('.relay-stage').evaluate(e => !e.classList.contains('relay-stale')), 15000));
  const st = await (await fetch(URL + '/api/state')).json();
  check('page survived kill -9', st.state.page === 31, 'page ' + st.state.page);
  check('act clock survived kill -9', st.state.actClock.running === true);
  await until(() => overlay.locator('.relay-page').count().then(n => n > 0));
  osc('/relay/page/next');
  check('overlay follows again after restart', await until(async () => await text(overlay, 'page') === '32', 15000));

  // Control page, at iPad size.
  const ipad = await browser.newContext({ viewport: { width: 1024, height: 768 }, hasTouch: true });
  const control = await ipad.newPage();
  control.on('pageerror', e => errors.push('control: ' + e.message));
  control.on('dialog', d => d.accept());
  await control.goto(URL + '/');
  await control.waitForFunction(() => document.getElementById('page').textContent === '32');
  await sleep(400); // clear of the double-press guard after the OSC press above
  await control.click('#next');
  check('control: + button', await until(async () => await control.textContent('#page') === '33'));
  await control.fill('#setpage', '40'); await control.click('#setbtn');
  check('control: set page', await until(async () => await text(overlay, 'page') === '40'));
  await control.fill('#msg', 'Five minutes'); await control.click('#msgsend');
  check('control: message reaches overlay', await until(() => shown(overlay, 'message')));
  await control.click('#modes [data-mode=paused]');
  check('control: paused mode', await until(() => shown(overlay, 'pause')));
  await control.click('#cpause');
  check('control: pause stops both clocks', await until(async () => { const s = (await (await fetch(URL + '/api/state')).json()).state; return !s.showClock.running && !s.actClock.running; }));
  await control.click('button[data-cmd="/relay/clock/act"]');
  check('control: new act restarts both with act near zero', await until(async () => { const s = (await (await fetch(URL + '/api/state')).json()).state; return s.showClock.running && s.actClock.running && s.actClock.accum === 0 && s.showClock.accum > 0; }));
  await control.click('#modes [data-mode=live]');
  await sleep(500); await shot(control, '7-control');
  const phone = await browser.newContext({ viewport: { width: 390, height: 844 } });
  const pc = await phone.newPage(); await pc.goto(URL + '/'); await sleep(500);
  check('control: no sideways scroll on a phone', await pc.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth));
  if (SHOTS) await pc.screenshot({ path: path.join(SHOTS, '8-control-phone.png'), fullPage: true });

  // Layout editor: drag an element, save, and see the overlay move.
  const editor = await ctx.newPage();
  editor.on('pageerror', e => errors.push('editor: ' + e.message));
  editor.on('dialog', d => d.accept());
  await editor.goto(URL + '/layout');
  await editor.waitForSelector('.handle');
  await sleep(300);
  const before = (await (await fetch(URL + '/api/layout')).json()).elements.page;
  const box = await editor.locator('.handle').nth(1).boundingBox(); // "page"
  await editor.mouse.move(box.x + box.width / 2, box.y + box.height / 2);
  await editor.mouse.down();
  await editor.mouse.move(box.x + box.width / 2 + 120, box.y + box.height / 2 - 200, { steps: 8 });
  await editor.mouse.up();
  check('editor: unsaved marker', (await editor.textContent('#dirty')).includes('Unsaved'));
  await shot(editor, '9-editor');
  await editor.click('#save');
  let after = null;
  check('editor: drag moved the element and saved', await until(async () => {
    after = (await (await fetch(URL + '/api/layout')).json()).elements.page;
    return after.x > before.x + 50 && after.y < before.y - 50;
  }), JSON.stringify(after));
  check('editor: overlay moved to match', await until(async () =>
    await overlay.locator('.relay-page').evaluate(e => e.style.left) === after.x + 'px'));
  check('editor: unsaved marker clears after saving', await until(async () => (await editor.textContent('#dirty')) === ''));
  await editor.selectOption('#preset', '1280x720'); await editor.click('#applysize'); await editor.click('#save');
  check('editor: resolution change applies', await until(async () => (await (await fetch(URL + '/api/layout')).json()).width === 1280));
  const fits = await overlay.evaluate(() => {
    const s = document.querySelector('.relay-stage').getBoundingClientRect();
    return Math.round(s.width) === 1920 && Math.round(s.height) === 1080;
  });
  check('overlay scales a 720p layout to fill a 1080p source', fits);
  await shot(overlay, '10-overlay-720-layout');

  // Show data page.
  const show = await ctx.newPage();
  show.on('pageerror', e => errors.push('show: ' + e.message));
  await show.goto(URL + '/show');
  await show.waitForFunction(() => document.querySelectorAll('#scenes tr').length === 3);
  await show.click('#addpage');
  const row = show.locator('#pages tr').last();
  await row.locator('input').nth(0).fill('40'); await row.locator('input').nth(1).fill('Interval after this page');
  await show.click('#save');
  check('show page: page message saved and live', await until(async () => await text(overlay, 'line') === 'Interval after this page'));
  await show.waitForFunction(() => document.querySelectorAll('#preview tr').length === 98);
  await shot(show, '11-show');

  check('no JavaScript errors', errors.length === 0, errors.join('; '));
  await browser.close();
})().catch(e => { console.error(e); failures++; }).finally(() => {
  if (proc) proc.kill('SIGKILL');
  fs.rmSync(data, { recursive: true, force: true });
  console.log(failures ? `${failures} FAILED` : 'all passed');
  process.exit(failures ? 1 : 0);
});
