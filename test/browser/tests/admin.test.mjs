// The admin page's charts (internal/admin/admin.js): drawn from /admin/data.json, and zoomed
// and scrolled together.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { DESKTOP, inEachBrowser, launch } from './helpers.mjs';

const load = '[data-timeline="minutes"]';
const info = (page) => page.textContent(`${load} .tl-info`);
const pressed = (page) => page.$$eval(`${load} button[data-span]`, (buttons) => buttons.filter((b) => b.getAttribute('aria-pressed') === 'true').map((b) => b.dataset.span));

inEachBrowser((t) => {
  test('the admin charts zoom and scroll together, and show the values pointed at', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      await s.page.waitForSelector('[data-chart="firstOpen"] .plot svg');
      for (const chart of ['requests', 'errors', 'page', 'memory', 'cpu', 'browsers', 'usageRequests', 'firstOpen', 'feature']) {
        assert.equal(await s.page.locator(`[data-chart="${chart}"] .plot svg`).count(), 1, `${chart} isn't drawn`);
      }
      // The sidebar jumps to a section and marks it.
      await s.page.click('.side a[href="#h-usage"]');
      await s.page.waitForFunction(() => document.querySelector('.side a[aria-current]')?.hash === '#h-usage');
      await s.page.click('.side a[href="#h-load"]');
      await s.page.waitForFunction(() => document.querySelector('.side a[aria-current]')?.hash === '#h-load');
      assert.deepEqual(await pressed(s.page), ['1440']);
      assert.match(await info(s.page), /each bar or point: 10 minutes/);

      await s.page.click(`${load} button[data-span="60"]`);
      await s.page.waitForFunction(() => document.querySelector('[data-timeline="minutes"] .tl-info').textContent.includes('1 minute'));
      assert.deepEqual(await pressed(s.page), ['60']);

      // Dragging a chart to the right shows earlier minutes, in all the charts.
      const plot = await s.page.locator(`${load} [data-chart="requests"] .plot`).boundingBox();
      const before = await info(s.page);
      await s.page.mouse.move(plot.x + plot.width / 2, plot.y + 90);
      await s.page.mouse.down();
      await s.page.mouse.move(plot.x + plot.width / 2 + 200, plot.y + 90, { steps: 4 });
      await s.page.mouse.up();
      await s.page.waitForFunction((b) => document.querySelector('[data-timeline="minutes"] .tl-info').textContent !== b, before);
      assert.deepEqual(await pressed(s.page), [], 'still marked as the last hour');

      // Pointing at a minute shows its values in every chart, for the same time.
      await s.page.mouse.move(plot.x + plot.width - 20, plot.y + 90);
      const readouts = await s.page.$$eval(`${load} .readout .when`, (els) => els.map((el) => el.textContent));
      assert.equal(readouts.length, 5);
      assert.ok(readouts.every((r) => r === readouts[0] && !r.startsWith('latest')), JSON.stringify(readouts));

      // Zooming out: twice the time, around the same middle.
      const zoomed = await info(s.page);
      await s.page.click(`${load} button[data-zoom="2"]`);
      await s.page.waitForFunction((b) => document.querySelector('[data-timeline="minutes"] .tl-info').textContent !== b, zoomed);
      const [from, to] = (await info(s.page)).match(/\d\d:\d\d/g).map((hm) => Number(hm.slice(0, 2)) * 60 + Number(hm.slice(3)));
      assert.ok([120, 121].includes((to - from + 1440) % 1440), await info(s.page));
      await s.page.click(`${load} button[data-span="10080"]`);
      // As many bars as fit at 3px or more: hours or three hours, by the charts' width.
      await s.page.waitForFunction(() => /each bar or point: (1|3) hours?$/.test(document.querySelector('[data-timeline="minutes"] .tl-info').textContent));
      assert.deepEqual(await pressed(s.page), ['10080']);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('a row of the usage table shows its feature per day, split by its values', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      await s.page.waitForSelector('[data-chart="feature"] .plot svg');
      const title = () => s.page.textContent('[data-chart="feature"] .chart-title');
      const first = s.page.locator('table.shares tr[data-key]').first();
      assert.equal(await first.getAttribute('aria-current'), '');
      assert.equal(await title(), 'Opened from the home screen');
      await s.page.click('table.shares tr[data-key="lang=de"]');
      assert.equal(await title(), 'Language');
      assert.equal(await first.getAttribute('aria-current'), null);
      assert.equal(await s.page.locator('table.shares tr[aria-current]').count(), 2, 'both rows of the language are marked');
      // The test site's one report today was in English: all of today's bar.
      await s.page.waitForFunction(() => document.querySelector('[data-chart="feature"] .readout').textContent.endsWith('1 report'));
      const legend = () => s.page.$$eval('[data-chart="feature"] .legend li', (items) => items.map((li) => li.textContent).join(' | '));
      await s.page.waitForFunction(() => document.querySelector('[data-chart="feature"] .legend li')?.textContent.startsWith('en'));
      assert.equal(await legend(), 'en100% · 1 | de0% · 0');
      await s.page.focus('table.shares tr[data-key="stars=0"]');
      await s.page.keyboard.press('Enter');
      assert.equal(await title(), 'Starred dishes');
      await s.page.waitForFunction(() => document.querySelectorAll('[data-chart="feature"] .legend li').length === 6);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('the admin page follows the theme set on the site', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.addInitScript(() => localStorage.setItem('mp', JSON.stringify({ v: 2, theme: 'dark' })));
      await s.page.goto(`${t.site.url}/admin`);
      assert.equal(await s.page.getAttribute('html', 'data-theme'), 'dark');
      assert.equal(await s.page.evaluate(() => getComputedStyle(document.body).backgroundColor), 'rgb(0, 0, 0)');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });
});
