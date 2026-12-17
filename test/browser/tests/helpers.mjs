// Shared by the browser tests: starts the test site (../site) and the browsers, and knows how
// to do the things every test does, like switching days.
//
// Every test runs in Chrome and in WebKit, Safari's engine, which behaves differently in ways
// that matter here (how a request that ran out of time fails, when it stops the offline
// worker). BROWSERS=chromium or BROWSERS=webkit runs only one of them.
import { execFileSync, spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { after, before, describe } from 'node:test';
import { chromium, webkit } from 'playwright-core';

const repo = new URL('../../../', import.meta.url).pathname;

const engines = (process.env.BROWSERS || 'chromium,webkit').split(',');
const launchers = { chromium, webkit };
// Chrome: CHROME_PATH, else where GitHub's Ubuntu runners have it. WebKit: Playwright's build
// (npm run install-webkit).
const chromePath = process.env.CHROME_PATH || '/usr/bin/google-chrome';

export const PHONE = { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true, deviceScaleFactor: 2 };
export const DESKTOP = { viewport: { width: 1440, height: 900 } };

// The canteens on FOOD2050 (the test site has the real list), so that the tests don't count on
// how many there are, or on their order.
export const food2050Canteens = JSON.parse(readFileSync(join(repo, 'internal/catalog/canteens.json'), 'utf8'))
  .canteens.filter((canteen) => canteen.food2050);

// inEachBrowser runs tests(t) once per browser, each in a suite of its own. t has the test site
// (t.site) and the browser's name (t.engine) once the suite started.
export function inEachBrowser(tests) {
  for (const engine of engines) {
    describe(engine, () => {
      const t = { engine };
      before(async () => { t.site = await startSite(); });
      after(() => t.site?.stop());
      tests(t);
    });
  }
}

// startSite builds and starts the test site on a free port.
async function startSite() {
  const binary = join(mkdtempSync(join(tmpdir(), 'mensaplan-site-')), 'site');
  execFileSync('go', ['build', '-o', binary, './test/browser/site'], { cwd: repo, stdio: 'inherit' });
  // COLORTERM: the photos of the Informatiker mode are drawn in colour only with it (see
  // internal/ascii).
  const child = spawn(binary, ['-addr', '127.0.0.1:0'], {
    stdio: ['ignore', 'pipe', 'inherit'], env: { ...process.env, COLORTERM: 'truecolor' },
  });
  const address = await new Promise((resolve, reject) => {
    child.stdout.on('data', (data) => {
      const ready = String(data).match(/ready (\S+)/);
      if (ready) resolve(ready[1]);
    });
    child.on('exit', (code) => reject(new Error(`test site exited with ${code}`)));
  });
  const url = `http://${address}`;
  return {
    url,
    stop: () => child.kill(),
    // The site's test controls (see ../site/main.go).
    change: (day) => fetch(`${url}/__test/change?day=${day}`, { method: 'POST' }).then((r) => r.text()),
    photo: (day) => fetch(`${url}/__test/photo?day=${day}`, { method: 'POST' }).then((r) => r.text()),
    mode: (query = '') => fetch(`${url}/__test/mode?${query}`, { method: 'POST' }),
    log: () => fetch(`${url}/__test/log`).then((r) => r.json()),
    stats: () => fetch(`${url}/__test/stats`).then((r) => r.json()),
  };
}

// launch opens the browser with a new, empty profile, and returns a session with its page.
// session.reopen() closes the browser and opens it again with the same profile, the way a
// phone reopens the app: the offline worker starts afresh, without what it kept in memory,
// and finds what it saved. Page errors are collected in session.errors.
export async function launch(t, options = PHONE) {
  const dir = mkdtempSync(join(tmpdir(), `mensaplan-${t.engine}-`));
  const start = () => launchers[t.engine].launchPersistentContext(dir, {
    ...options,
    ...(t.engine === 'chromium' && {
      executablePath: chromePath,
      args: process.env.CI ? ['--no-sandbox'] : [], // GitHub's runners don't allow Chrome's own sandbox
    }),
  });
  const session = { errors: [] };
  const attach = async (context) => {
    session.context = context;
    session.page = context.pages()[0] || await context.newPage();
    session.page.on('pageerror', (error) => {
      // WebKit also reports a photo that couldn't load (the worker answers an error for one it
      // didn't save, offline), which is no script error.
      if (/^(Response served by service worker is an error|Cannot load .*)$/.test(error.message)) return;
      session.errors.push(error.message);
    });
  };
  await attach(await start());
  session.reopen = async () => {
    await session.context.close();
    await attach(await start());
    return session.page;
  };
  session.close = async () => {
    await session.context.close();
    rmSync(dir, { recursive: true, force: true });
  };
  return session;
}

// openSite opens the site in a new profile and waits until the offline worker has saved every
// day the picker offers, and their photos. The session (see launch) also has those days.
export async function openSite(t, options = PHONE) {
  const session = await launch(t, options);
  await session.page.goto(`${t.site.url}/`);
  session.days = await session.page.$$eval('.cal a[data-day-link]', (links) => links.map((a) => new URL(a.href).searchParams.get('day')));
  await waitFor(session.page, async (n) => {
    const pages = await caches.open('mp-pages');
    const keys = await pages.keys();
    if (keys.length < n) return false;
    const wanted = new Set();
    for (const key of keys) {
      const html = await (await pages.match(key)).text();
      for (const path of html.match(/\/photos\/[0-9a-f]+(?:-large\d*)?\.jpg/g) || []) wanted.add(path);
    }
    const photos = await caches.open('mp-photos');
    const have = new Set((await photos.keys()).map((r) => new URL(r.url).pathname));
    return [...wanted].every((path) => have.has(path));
  }, session.days.length, { timeout: 30000, polling: 250 });
  await t.site.log(); // start the tests' request log from here
  return session;
}

// waitFor waits until fn, run in the page with arg, returns something true, also when fn is
// async (page.waitForFunction would take its promise for true). It returns that value.
export async function waitFor(page, fn, arg, { timeout = 10000, polling = 100 } = {}) {
  const end = Date.now() + timeout;
  for (;;) {
    const value = await page.evaluate(fn, arg).catch(() => undefined); // a page coming in between
    if (value) return value;
    if (Date.now() > end) throw new Error(`waited ${timeout} ms for: ${String(fn).slice(0, 200)}`);
    await new Promise((resolve) => setTimeout(resolve, polling));
  }
}

// switchTo picks a day in the picker, as a visitor would, and waits until it is shown and
// faded in. It returns how long that took and whether the placeholder cards showed meanwhile.
export async function switchTo(page, day) {
  await page.click('#when');
  await page.waitForSelector('#when.morphed', { state: 'attached' }); // opened all the way: until then, taps miss
  await page.evaluate(() => {
    window.testSwitch = { start: performance.now(), skeletons: false };
    new MutationObserver(() => {
      if (document.documentElement.matches('.loading.waiting')) window.testSwitch.skeletons = true;
    }).observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
  });
  await page.click(`.cal a[href="/?day=${day}"]`);
  await page.waitForFunction((day) => document.body.dataset.date === day
    && !document.documentElement.classList.contains('loading')
    && document.getElementById('canteens').getAnimations().length === 0, day, { timeout: 10000 });
  return page.evaluate(() => ({ ms: performance.now() - window.testSwitch.start, skeletons: window.testSwitch.skeletons }));
}

// dishNames lists the names of the dishes shown.
export const dishNames = (page) => page.$$eval('.dishes:not([hidden]) > .dish:not([hidden]) .name-text', (names) => names.map((n) => n.textContent));

// connection is what the offline worker knows about the connection: 'online', 'offline' or
// 'unknown' (see the connection in sw.js).
export const connection = (page) => page.evaluate(() => new Promise((resolve) => {
  const channel = new MessageChannel();
  channel.port1.onmessage = (e) => resolve(e.data);
  navigator.serviceWorker.controller.postMessage({ connection: true }, [channel.port2]);
}));

// forgetPhotos deletes the saved small photos of a day, as if saving them hadn't got that far.
// (The test site doesn't let the browser keep photos itself.)
export const forgetPhotos = (page, day) => page.evaluate(async (day) => {
  const html = await (await (await caches.open('mp-pages')).match(new URL(`/?day=${day}`, location.href).href)).text();
  const photos = await caches.open('mp-photos');
  for (const path of new Set(html.match(/\/photos\/[0-9a-f]+\.jpg/g))) await photos.delete(new URL(path, location.href).href);
}, day);

// noticeShown says whether the offline notice shows.
export const noticeShown = (page) => page.$eval('#offline', (notice) => !notice.hidden);
