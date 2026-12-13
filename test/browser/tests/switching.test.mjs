// Switching days in place, through the offline worker (app.js switchDay, sw.js checkedPage).
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { dishNames, inEachBrowser, launch, openSite, switchTo, waitFor } from './helpers.mjs';

inEachBrowser((t) => {
  test('a saved day shows at once, without placeholders and without downloading it again', async () => {
    const s = await openSite(t);
    try {
      await s.page.evaluate(() => { window.samePage = true; });
      const switched = await switchTo(s.page, s.days[1]);
      assert.equal(switched.skeletons, false, 'the placeholders showed');
      assert.ok(switched.ms < 1500, `took ${Math.round(switched.ms)} ms`);
      assert.equal(new URL(s.page.url()).searchParams.get('day'), s.days[1]);
      assert.ok((await dishNames(s.page)).every((name) => name.endsWith('day 2')), 'not the second day\'s dishes');
      assert.equal(await s.page.evaluate(() => window.samePage), true, 'the page was loaded again');
      assert.equal(await s.page.evaluate(() => document.body.dataset.saved), undefined, 'shown as unchecked');
      // The server's answer from opening the site (under a minute ago) will do: nothing is
      // downloaded. (/api/days is asked every 10 s anyway, see the connection in app.js.)
      assert.deepEqual((await t.site.log()).filter((r) => r !== '/api/days'), []);

      // Reopened, the worker asks the server which days changed, and downloads none.
      const page = await s.reopen();
      await page.goto(`${t.site.url}/`);
      // Checked: every day is offered again.
      await page.waitForFunction(() => document.querySelectorAll('.cal a.unsaved').length === 0, null, { timeout: 10000 });
      assert.equal((await switchTo(page, s.days[2])).skeletons, false, 'the placeholders showed');
      const log = await t.site.log();
      assert.deepEqual(log.filter((r) => r !== '/api/days'), [], `downloaded: ${log}`);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('a saved day whose menus changed is downloaded again, once', async () => {
    const s = await openSite(t);
    try {
      await t.site.change(s.days[3]);
      const page = await s.reopen(); // a worker that doesn't know of the change yet
      await page.goto(`${t.site.url}/`);
      // Saving the days notices the change and saves the new copy.
      await waitFor(page, async (day) => (await (await (await caches.open('mp-pages')).match(new URL(`/?day=${day}`, location.href).href)).text()).includes('(changed)'), s.days[3]);
      await switchTo(page, s.days[3]);
      assert.ok((await dishNames(page)).some((name) => name.endsWith('(changed)')), 'the old menus are shown');
      const log = await t.site.log();
      assert.equal(log.filter((r) => r.startsWith(`/?day=${s.days[3]}`)).length, 1, `asked: ${log}`);
      assert.equal(log.filter((r) => r.startsWith('/?day=')).length, 1, `asked: ${log}`);

      // Back and forth, nothing is downloaded.
      await switchTo(page, s.days[0]);
      await switchTo(page, s.days[3]);
      assert.ok((await dishNames(page)).some((name) => name.endsWith('(changed)')));
      assert.deepEqual((await t.site.log()).filter((r) => r.startsWith('/?day=')), []);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('offline, a saved day comes from the saved copy at once, with the offline notice', async () => {
    const s = await openSite(t);
    try {
      await t.site.mode('down=1');
      await s.context.setOffline(true);
      const switched = await switchTo(s.page, s.days[1]);
      assert.ok(switched.ms < 1500, `took ${Math.round(switched.ms)} ms`);
      assert.ok((await dishNames(s.page)).every((name) => name.endsWith('day 2')));
      await s.page.waitForFunction(() => !document.getElementById('offline').hidden, null, { timeout: 5000 });
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });

  test('on a slow connection, the saved copy comes after a short wait and is checked after', async () => {
    const s = await openSite(t);
    try {
      await t.site.mode('delay=2500');
      const page = await s.reopen(); // a worker without the server's last answer
      await page.goto(`${t.site.url}/`);
      const switched = await switchTo(page, s.days[1]);
      assert.ok(switched.ms < 2000, `waited for the server: ${Math.round(switched.ms)} ms`);
      assert.ok(await page.evaluate(() => document.body.dataset.saved), 'not marked to be checked');
      // Once the server answers, the check finds the copy current: no notice, every day offered.
      await t.site.mode();
      await page.waitForFunction(() => document.getElementById('offline').hidden
        && document.querySelectorAll('.cal a.unsaved').length === 0, null, { timeout: 10000 });
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });

  test('opening the site shows the saved copy, then the new menus in place when they changed', async () => {
    const s = await openSite(t);
    try {
      await t.site.change(s.days[0]);
      await s.page.goto(`${t.site.url}/?day=${s.days[0]}`); // the saved copy, checked after
      await s.page.evaluate(() => { window.samePage = true; });
      await s.page.waitForFunction(() => [...document.querySelectorAll('.name-text')].some((n) => n.textContent.endsWith('(changed)')), null, { timeout: 10000 });
      assert.equal(await s.page.evaluate(() => window.samePage), true, 'the page was loaded again');
      assert.equal(await s.page.evaluate(() => document.body.dataset.saved), undefined, 'still marked to be checked');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('a photo that came later fades in on its dish alone', async () => {
    const s = await openSite(t);
    try {
      const [, canteen] = (await t.site.photo(s.days[0])).split(' ');
      await t.site.mode('delay=1000'); // the server answers once the page is marked
      await s.page.goto(`${t.site.url}/?day=${s.days[0]}`); // the saved copy, checked after
      const lunch = `.canteen[data-id="${canteen}"] .dishes[data-meal="lunch"]`;
      const thumbs = await s.page.$$eval(`${lunch} .thumb`, (imgs) => imgs.map((img) => img.getAttribute('src')));
      assert.equal(thumbs.length, 2);
      await s.page.evaluate(() => {
        window.samePage = true;
        for (const dish of document.querySelectorAll('.dish')) dish.dataset.mark = '';
      });
      await s.page.waitForFunction((lunch) => document.querySelectorAll(`${lunch} .thumb`).length === 3, lunch, { timeout: 10000 });
      // The new photo is loaded as it shows (the others may wait for the lunch to show).
      await waitFor(s.page, ({ lunch, thumbs }) => [...document.querySelectorAll(`${lunch} .thumb`)]
        .find((img) => !thumbs.includes(img.getAttribute('src')))?.naturalWidth > 0, { lunch, thumbs }, { timeout: 3000 });
      assert.equal(await s.page.evaluate(() => window.samePage), true, 'the page was loaded again');
      assert.equal(await s.page.$$eval('.dish:not([data-mark])', (dishes) => dishes.length), 0, 'the dishes were replaced');
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });

  test('new menus fade in where the visitor is, with the dish they opened still open', async () => {
    const s = await openSite(t);
    try {
      await t.site.change(s.days[0]);
      await t.site.mode('delay=1500'); // the server answers once a dish is open
      await s.page.goto(`${t.site.url}/?day=${s.days[0]}`); // the saved copy, checked after
      await s.page.evaluate(() => { window.samePage = true; });
      await s.page.waitForFunction(() => !document.documentElement.classList.contains('loading'));
      await s.page.locator('.dishes:not([hidden]) > .dish:not([hidden]) summary').last().click();
      await new Promise((resolve) => setTimeout(resolve, 800)); // it opens
      const place = () => s.page.evaluate(() => {
        const dish = document.querySelector('.dish details[open]')?.closest('.dish');
        return { dish: dish?.dataset.name, top: Math.round(dish?.getBoundingClientRect().top), scrolled: scrollY };
      });
      const before = await place();
      assert.ok(before.dish && before.scrolled > 0, `opened ${JSON.stringify(before)}`);
      await s.page.waitForFunction(() => [...document.querySelectorAll('.name-text')].some((n) => n.textContent.endsWith('(changed)')), null, { timeout: 15000 });
      await new Promise((resolve) => setTimeout(resolve, 1000)); // the menus fade in
      const after = await place();
      assert.equal(after.dish, before.dish, 'the open dish closed');
      assert.ok(Math.abs(after.top - before.top) <= 2, `moved from ${before.top} to ${after.top}`);
      assert.equal(await s.page.evaluate(() => window.samePage), true, 'the page was loaded again');
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });

  test('after a deploy, opening the site keeps the saved copy, and the next start opens the new version', async () => {
    const s = await openSite(t);
    try {
      await t.site.mode('deployed=1');
      await s.page.goto(`${t.site.url}/?day=${s.days[0]}`); // the saved copy, checked after
      await s.page.evaluate(() => { window.samePage = true; });
      const versionShown = (page) => page.evaluate(() => new URL(document.querySelector('script[src*="/static/app.js"]').src).searchParams.get('v'));
      const old = await versionShown(s.page);
      // Every day is saved again, with the new version.
      await waitFor(s.page, async ({ days, old }) => {
        const pages = await caches.open('mp-pages');
        for (const day of days) {
          const html = await (await pages.match(new URL(`/?day=${day}`, location.href).href))?.text();
          if (!html || html.includes(`app.js?v=${old}"`)) return false;
        }
        return true;
      }, { days: s.days, old }, { timeout: 20000, polling: 200 });
      await new Promise((resolve) => setTimeout(resolve, 1000)); // time to load the page again, or a day twice
      assert.equal(await s.page.evaluate(() => window.samePage), true, 'the page was loaded again');
      assert.equal(await versionShown(s.page), old);
      const fetched = (await t.site.log()).filter((entry) => entry.startsWith('/?day='));
      for (const day of s.days) {
        assert.equal(fetched.filter((entry) => new URLSearchParams(entry.slice(2)).get('day') === day).length, 1, `${day}, downloaded: ${fetched.join(', ')}`);
      }

      const page = await s.reopen();
      await page.goto(`${t.site.url}/?day=${s.days[0]}`);
      assert.notEqual(await versionShown(page), old, 'the next start shows the old version');
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });

  test('a saved day that has passed is not offered, and is deleted once the page opened', async () => {
    const s = await openSite(t);
    try {
      const past = new URL('/?day=2000-01-03', t.site.url).href;
      await s.page.evaluate(async ({ day, past }) => {
        const pages = await caches.open('mp-pages');
        await pages.put(past, await pages.match(new URL(`/?day=${day}`, location.href).href));
      }, { day: s.days[0], past });
      const { page } = s;
      // Every page shown, with the days it offers, also one loaded again right away.
      await page.addInitScript(() => document.addEventListener('DOMContentLoaded', () => {
        sessionStorage.setItem('shown', `${sessionStorage.getItem('shown') || ''} ${document.body.dataset.date}/${document.body.dataset.savedDays || ''}`);
      }));
      await page.goto(`${t.site.url}/`);
      await waitFor(page, async (past) => !(await (await caches.open('mp-pages')).match(past)), past);
      const shown = await page.evaluate(() => sessionStorage.getItem('shown'));
      assert.ok(shown.trim().startsWith(`${s.days[0]}/`) && !shown.includes('2000-01-03'), `shown: ${shown}`);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  // iPhones in flight mode don't fail requests, they keep them waiting. Going offline while the
  // offline worker still saves the large photos must not keep the saved pages from working.
  test('going offline while photos are still being saved, the saved site still works', async () => {
    const s = await launch(t);
    try {
      await t.site.mode('photodelay=1000'); // the large photos take a while
      await s.page.goto(`${t.site.url}/`);
      const days = await s.page.$$eval('.cal a[data-day-link]', (links) => links.length);
      // The pages and their scripts are saved, a large photo is on its way.
      await waitFor(s.page, async (days) => {
        const names = await caches.keys();
        const count = async (name) => (names.includes(name) ? (await (await caches.open(name)).keys()).length : 0);
        return await count('mp-pages') === days && names.some((name) => name.startsWith('mp-static-'))
          && (await (await caches.open('mp-photos')).keys()).some((r) => r.url.includes('-large'));
      }, days, { timeout: 20000, polling: 200 });

      await t.site.mode('hang=1');
      await s.page.goto(`${t.site.url}/`, { waitUntil: 'commit' });
      // The script runs: it shows the offline notice, and the day picker opens.
      await s.page.waitForFunction(() => document.getElementById('offline') && !document.getElementById('offline').hidden, null, { timeout: 5000 });
      await s.page.click('#when');
      await s.page.waitForSelector('#when.morphed', { state: 'attached', timeout: 5000 });
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });
});
