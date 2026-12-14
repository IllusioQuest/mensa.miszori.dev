// The anonymous usage report (sendStats in app.js): once a day per browser, only whether
// features are on, never their contents, and none at all when the visitor turned it off or the
// browser asks sites not to track.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { inEachBrowser, launch } from './helpers.mjs';

// The report goes out a few seconds after the menus are up (STATS_DELAY in app.js).
const afterReport = () => new Promise((resolve) => setTimeout(resolve, 4500));

// Settings for a new profile, saved before the page loads.
const withSettings = (page, settings) => page.addInitScript((s) => {
  if (!localStorage.getItem('mp')) localStorage.setItem('mp', JSON.stringify(s));
}, settings);

inEachBrowser((t) => {
  test('one report a day, saying which features are on but not what is chosen in them', async () => {
    const s = await launch(t);
    try {
      await t.site.stats(); // start empty
      await withSettings(s.page, { v: 2, hide: ['gluten', 'milk'], diet: 'vegan', star: ['Secret pasta'], open: true });
      await s.page.goto(`${t.site.url}/`);
      assert.equal(await s.page.getAttribute('[data-setting="stats"]', 'aria-checked'), 'true', 'the setting is on until turned off');
      await afterReport();
      const first = await t.site.stats();
      assert.equal(first.counted.length, 1, JSON.stringify(first));
      const report = first.counted[0];
      assert.equal(report.diet, 'vegan');
      assert.equal(report.allergens, 'yes');
      assert.equal(report.stars, '1');
      assert.equal(report.favourites, '0');
      assert.equal(report.open, 'yes');
      assert.equal(report.app, 'no');
      assert.ok(!first.posted.some((body) => /gluten|milk|Secret/.test(body)), `a report names what was chosen: ${first.posted}`);

      await s.page.reload();
      await afterReport();
      assert.deepEqual((await t.site.stats()).posted, [], 'a second report on the same day');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('no report once the setting is turned off', async () => {
    const s = await launch(t);
    try {
      await t.site.stats();
      // Turned off on the first visit, before the report goes out.
      await s.page.goto(`${t.site.url}/`);
      await s.page.evaluate(() => document.querySelector('[data-setting="stats"]').click());
      assert.equal(await s.page.getAttribute('[data-setting="stats"]', 'aria-checked'), 'false');
      assert.equal(await s.page.evaluate(() => JSON.parse(localStorage.getItem('mp')).stats), false);
      await afterReport();
      assert.deepEqual((await t.site.stats()).posted, [], 'a report although turned off');
      // And it stays off on the next visit.
      await s.page.reload();
      assert.equal(await s.page.getAttribute('[data-setting="stats"]', 'aria-checked'), 'false');
      await afterReport();
      assert.deepEqual((await t.site.stats()).posted, []);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('no report when the browser asks sites not to track (Global Privacy Control)', async () => {
    const s = await launch(t);
    try {
      await t.site.stats();
      await s.page.addInitScript(() => Object.defineProperty(Navigator.prototype, 'globalPrivacyControl', { get: () => true }));
      await s.page.goto(`${t.site.url}/`);
      await afterReport();
      assert.deepEqual((await t.site.stats()).posted, []);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });
});
