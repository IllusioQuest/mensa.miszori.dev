// The admin page's charts (internal/admin/admin.js): drawn from /admin/data.json, and zoomed
// and scrolled together.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { DESKTOP, PHONE, food2050Canteens, inEachBrowser, launch } from './helpers.mjs';

const load = '[data-timeline="minutes"]';
const info = (page) => page.textContent(`${load} .tl-info`);
// Every menu page on FOOD2050, in the order of the refreshes' cells. In the test site's latest
// refresh the second one failed (see recordRuns in ../site/main.go).
const menuPages = food2050Canteens.flatMap((canteen) => canteen.food2050.map(({ meal }) => ({ canteen: canteen.name, meal })));
const failing = menuPages[1].canteen;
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

  test('a refresh opens to show each menu page, and the arrows turn to older refreshes', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      const rows = s.page.locator('#refreshes tr.run');
      const open = () => s.page.$$eval('#refreshes tr.run', (all) => all.flatMap((row, i) => (row.nextElementSibling.hidden ? [] : [i])));
      const readout = () => s.page.textContent('#refreshes tr.run-pages:not([hidden]) .strip-readout');
      assert.equal(await rows.count(), 20);
      assert.deepEqual(await open(), []);

      // Clicking anywhere on a row opens it, and closes the one open before.
      await rows.nth(1).click();
      assert.deepEqual(await open(), [1]);
      await rows.nth(0).click();
      assert.deepEqual(await open(), [0]);

      // Pointing at a cell names its menu page and the result.
      const cells = s.page.locator('#refreshes tr.run-pages:not([hidden]) .cell');
      const hint = await readout();
      await cells.nth(0).hover();
      assert.equal(await readout(), 'ETH (all canteens)ok');
      await cells.nth(1).hover();
      assert.match(await readout(), / · (lunch|dinner)no dishes in any week$/);
      await cells.nth(2).hover();
      assert.match(await readout(), / · (lunch|dinner)failed: 503 Service Unavailable$/);
      await s.page.locator('#h-refresh').hover();
      assert.equal(await readout(), hint);
      await cells.nth(0).focus();
      await s.page.keyboard.press('ArrowRight');
      assert.match(await readout(), /no dishes in any week$/);
      await rows.nth(0).click();
      assert.deepEqual(await open(), []);

      // 45 refreshes: three pages, the last with five.
      const pager = () => s.page.textContent('#refreshes .pager [aria-live]');
      const turn = async (to, text) => {
        await s.page.click(`#refreshes .pager [data-to="${to}"]`);
        await s.page.waitForFunction((want) => document.querySelector('#refreshes .pager [aria-live]').textContent === want, text);
      };
      assert.equal(await pager(), 'Page 1 of 3');
      assert.equal(await s.page.locator('#refreshes [data-to="newer"]').count(), 0);
      const newest = await rows.nth(0).textContent();
      await turn('older', 'Page 2 of 3');
      assert.equal(await rows.count(), 20);
      assert.notEqual(await rows.nth(0).textContent(), newest);
      await rows.nth(3).click();
      assert.deepEqual(await open(), [3], 'rows of another page open too');
      await turn('older', 'Page 3 of 3');
      assert.equal(await rows.count(), 5);
      assert.equal(await s.page.locator('#refreshes [data-to="older"]').count(), 0);
      await turn('newer', 'Page 2 of 3');
      await turn('newer', 'Page 1 of 3');
      assert.equal(await rows.nth(0).textContent(), newest);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('the weekday chart shows the average per weekday, and the days behind it', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      await s.page.waitForSelector('#weekday-average .plot svg');
      // The test site's last four Mondays: 14, 10, 10 and 10 reports, and so on.
      assert.deepEqual(await s.page.$$eval('#weekday-average .value', (els) => els.map((el) => el.textContent)), ['11', '21', '31', '41', '51', '61', '71']);
      const readout = () => s.page.textContent('#weekday-average .readout');
      const days = () => s.page.$$eval('#weekday-average .legend .legend-num', (els) => els.map((el) => el.textContent));
      assert.equal(await readout(), 'busiest Sunday71 · 4 days');
      const plot = await s.page.locator('#weekday-average .plot').boundingBox();
      await s.page.locator('#weekday-average .plot').hover({ position: { x: 60, y: plot.height / 2 } });
      assert.equal(await readout(), 'Monday11 · 4 days');
      assert.deepEqual(await days(), ['14', '10', '10', '10']);
      await s.page.locator('#h-weekdays').hover();
      assert.equal(await readout(), 'busiest Sunday71 · 4 days');
      await s.page.focus('#weekday-average .plot');
      await s.page.keyboard.press('ArrowRight');
      await s.page.keyboard.press('ArrowRight');
      assert.equal(await readout(), 'Tuesday21 · 4 days');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('this week shows its days so far, and last week for the others', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      await s.page.waitForSelector('#this-week .plot svg');
      // The test site's last seven days had 14 reports on the Monday, 24 on the Tuesday, and so
      // on: some of them were this week, the others last week, in grey.
      assert.deepEqual(await s.page.$$eval('#this-week .value', (els) => els.map((el) => el.textContent)), ['14', '24', '34', '44', '54', '64', '74']);
      const today = await s.page.evaluate(() => ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'].indexOf(new Date().toLocaleDateString('en', { weekday: 'short', timeZone: 'Europe/Zurich' })));
      assert.deepEqual(await s.page.$$eval('#this-week .plot .bar', (els) => els.map((el) => el.matches('.old'))), [0, 1, 2, 3, 4, 5, 6].map((i) => i >= today));
      const scale = (id) => s.page.$$eval(`#${id} .plot text[text-anchor="end"]`, (els) => els.map((el) => el.textContent));
      assert.deepEqual(await scale('this-week'), await scale('weekday-average'), 'the charts have different scales');
      await s.page.focus('#this-week .plot');
      await s.page.keyboard.press('ArrowLeft');
      assert.match(await s.page.textContent('#this-week .readout'), /^Sunday \d\d\.\d\d\. last week74$/);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  for (const [name, device] of [['stays in sight on a wide screen', DESKTOP], ['scrolls away on a phone', PHONE]]) {
    test(`the heading of the part being read ${name}, and links stop below what is pinned`, async () => {
      const s = await launch(t, device);
      try {
        await s.page.goto(`${t.site.url}/admin`);
        await s.page.waitForSelector('#this-week .plot svg');
        for (const [link, part] of [['h-days', 'health'], ['h-weekdays', 'usage'], ['h-usage', 'usage']]) {
          await s.page.click(`.side a[href="#${link}"]`);
          await s.page.waitForFunction((id) => document.querySelector('.side a[aria-current]')?.hash === `#${id}`, link);
          const at = await s.page.evaluate(([link, part]) => {
            const box = (el) => el.getBoundingClientRect();
            const title = box(document.querySelector(`#${part} .part-title`));
            return { bar: box(document.querySelector('.topbar')).bottom, links: box(document.querySelector('.side')).bottom, top: title.top, bottom: title.bottom, section: box(document.getElementById(link)).top };
          }, [link, part]);
          if (device === PHONE) {
            assert.ok(at.bottom < 0, `${part}: the heading is still at ${at.top}`);
            assert.ok(at.section >= at.links, `${link} is at ${at.section}, under the row of links, which ends at ${at.links}`);
          } else {
            assert.ok(Math.abs(at.top - at.bar) <= 1, `${part}: the heading is at ${at.top}, the top bar ends at ${at.bar}`);
            assert.ok(at.section >= at.bottom, `${link} is at ${at.section}, under the heading, which ends at ${at.bottom}`);
          }
        }
        assert.deepEqual(s.errors, []);
      } finally {
        await s.close();
      }
    });
  }

  test('warnings of the same kind share a line, which opens to show each', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      const lines = s.page.locator('#live-logs tbody tr');
      assert.equal(await lines.count(), 2);
      // The test site logs one for each canteen on FOOD2050 and each of three weeks.
      const canteens = food2050Canteens.length;
      const line = await lines.nth(0).textContent();
      assert.ok(line.includes(`FOOD2050 refresh failed, keeping previous menus ${canteens * 3}× ${canteens} canteens, 3 weeks: server misbehaving`), line);
      assert.equal(await s.page.locator('.log-group li').first().isVisible(), false);
      await lines.nth(0).locator('summary').click();
      assert.equal(await s.page.locator('.log-group li').count(), canteens * 3);
      assert.equal(await s.page.locator('.log-group li').first().isVisible(), true);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  const HUGE = { viewport: { width: 2547, height: 1172 } };
  for (const [name, device] of [['a huge screen', HUGE], ['a wide screen', DESKTOP], ['a phone', PHONE]]) {
    test(`a long error doesn't make the page wider, and can be read in full, on ${name}`, async () => {
      const s = await launch(t, device);
      try {
        await s.page.goto(`${t.site.url}/admin`);
        const widths = () => s.page.evaluate(() => {
          const scroll = document.querySelector('#refreshes .scroll');
          return { page: document.documentElement.scrollWidth - document.documentElement.clientWidth, table: scroll.scrollWidth };
        });
        const row = s.page.locator('#refreshes tr.run').nth(1);
        const before = await widths();
        assert.equal(before.page, 0);
        if (device !== PHONE) {
          // Every table with texts of any length fits, also with all that can be opened open.
          await s.page.$$eval('details', (all) => all.forEach((d) => { d.open = true; }));
          const wide = await s.page.$$eval('#health .scroll, #manage .scroll', (all) => all.filter((el) => el.scrollWidth > el.clientWidth).map((el) => el.querySelector('caption').textContent));
          assert.deepEqual(wide, [], 'tables wider than the page');
        }
        // On a huge screen the width is fixed, whatever is on the page: here also a long line of
        // words, like the list of failing canteens when all of them fail.
        const main = () => s.page.$eval('main', (el) => el.getBoundingClientRect().width);
        const width = await main();
        if (device === HUGE) assert.equal(width, 1400);
        await s.page.$eval('#live-status .notice-line', (el) => { el.append(' Mensa'.repeat(800)); });
        assert.equal(await main(), width, 'a long line made the page wider');
        assert.equal((await widths()).page, 0);
        const line = await s.page.locator('#refreshes tr.run').nth(2).boundingBox();
        assert.equal((await row.boundingBox()).height, line.height, 'the error takes more than its one line');
        await row.locator('button').click();
        const shown = s.page.locator('#refreshes tr.run-pages:not([hidden])');
        assert.match(await shown.locator('.run-error').textContent(), /^ETH: eth: english menus: .* \(the end\)$/);
        await shown.locator('.cell').first().hover();
        assert.match(await shown.locator('.strip-readout').textContent(), /\(the end\)$/);
        assert.deepEqual(await widths(), before);
        for (const part of ['.run-error', '.strip-readout span']) {
          const box = await shown.locator(part).boundingBox();
          assert.ok(box.x >= 0 && box.x + box.width <= device.viewport.width, `${part} is cut off`);
        }
      } finally {
        await s.close();
      }
    });
  }

  test('Manage fetches a failed canteen again, and shows the result everywhere', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      const status = () => s.page.textContent('.manage-status');
      const finished = (text) => s.page.waitForFunction((want) => document.querySelector('.manage-status').textContent === want, text);
      const failed = s.page.locator('#manage button[data-target="failed"]');
      const row = s.page.locator('#manage tr[data-failed]');
      assert.equal(await row.count(), 1);
      assert.ok((await row.textContent()).startsWith(`${failing}failed: 503 Service Unavailable`), await row.textContent());
      assert.equal(await failed.textContent(), 'Fetch all failed (1)');
      assert.ok((await s.page.textContent('#live-status')).includes(`Failing ${failing}`));

      await row.locator('button').click();
      await s.page.waitForFunction(() => [...document.querySelectorAll('#manage button[data-do="refresh"]')].every((b) => b.disabled));
      await finished(`${failing}: ok`);
      assert.equal(await row.count(), 0);
      assert.equal(await failed.isDisabled(), true, 'nothing is left to fetch again');
      assert.equal(await s.page.locator('#manage tr[data-row] button:disabled').count(), 0);
      assert.ok(!(await s.page.textContent('#live-status')).includes(`Failing ${failing}`));
      // The history has it as a row of its own, with only that canteen's cells.
      const latest = s.page.locator('#refreshes tr.run').first();
      assert.match(await latest.textContent(), /manual/);
      await latest.click();
      const cells = '#refreshes tr.run-pages:not([hidden]) .cell';
      const fetched = menuPages.filter(({ canteen }) => canteen === failing).map(({ canteen, meal }) => `${canteen} · ${meal}`);
      assert.deepEqual(await s.page.$$eval(`${cells}.good`, (all) => all.map((c) => c.dataset.name)), fetched);
      assert.equal(await s.page.locator(`${cells}.none`).count(), 1 + menuPages.length - fetched.length); // ETH has a cell too

      await s.page.click('#manage button[data-target="all"]');
      await finished('Done: nothing is failing');
      // With a refresh running already, the page says so once loaded, and offers the buttons after.
      await s.page.evaluate(() => fetch('/admin/refresh', { method: 'POST', body: new URLSearchParams({ target: 'all' }) }));
      await s.page.reload();
      await finished('A refresh is running…');
      await finished('');
      assert.equal(await s.page.locator('#manage tr[data-row] button:disabled').count(), 0);
      assert.equal(await status(), '');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  // After the tests that count on the refreshes the site began with: this adds one, as does the
  // one before.
  test('the page updates itself, and keeps what is open; its clock runs', async () => {
    const s = await launch(t, DESKTOP);
    try {
      await s.page.clock.install();
      await s.page.goto(`${t.site.url}/admin`);
      await s.page.waitForSelector('#this-week .plot svg');
      const time = () => s.page.textContent('#clock');
      const before = await time();
      assert.match(before, /^\d\d:\d\d:\d\d$/);
      await s.page.waitForFunction((b) => document.getElementById('clock').textContent !== b, before);

      const rows = s.page.locator('#refreshes tr.run');
      const opened = await rows.nth(2).getAttribute('data-id');
      await rows.nth(2).locator('button').click();
      await s.page.locator('#live-logs summary').first().click();
      await s.page.click('table.shares tr[data-key="lang=de"]');
      await s.page.focus('table.shares tr[data-key="lang=de"]');
      // A refresh runs on the server, unasked by this page.
      await s.page.evaluate(() => fetch('/admin/refresh', { method: 'POST', body: new URLSearchParams({ target: 'eth' }) }));
      await new Promise((resolve) => setTimeout(resolve, 1000));
      await s.page.$eval('#live-shares caption', (el) => { el.dataset.same = ''; });
      assert.notEqual(await rows.nth(3).getAttribute('data-id'), opened);
      await s.page.clock.fastForward(60000);
      await s.page.waitForFunction((id) => document.querySelectorAll('#refreshes tr.run')[3].dataset.id === id, opened);
      assert.equal(await s.page.locator(`#refreshes tr.run[data-id="${opened}"] + tr.run-pages`).isVisible(), true, 'the open refresh closed');
      assert.equal(await s.page.locator('#refreshes tr.run.open').count(), 1);
      assert.equal(await s.page.locator('.log-group').first().getAttribute('open'), '', 'the open warnings closed');
      assert.equal(await s.page.locator('table.shares tr[aria-current]').count(), 2);
      assert.equal(await s.page.evaluate(() => document.activeElement.dataset.key), 'lang=de');
      assert.equal(await s.page.locator('#live-shares caption[data-same]').count(), 1, 'a part that did not change was replaced');

      // Another page of refreshes stays.
      await s.page.click('#refreshes .pager [data-to="older"]');
      await s.page.waitForFunction(() => document.querySelector('#refreshes .pager').dataset.page === '2');
      const answer = s.page.waitForResponse((r) => r.url().endsWith('/admin?refreshes=2'));
      await s.page.clock.fastForward(60000);
      await answer;
      assert.equal(await s.page.getAttribute('#refreshes .pager', 'data-page'), '2');

      // Without an answer the page says so, until there is one again.
      const note = (text) => s.page.waitForFunction((want) => document.querySelector('.live-note').textContent.startsWith(want) && (want || !document.querySelector('.live-note').textContent), text);
      await s.page.context().route('**/admin*', (route) => route.abort());
      await s.page.clock.fastForward(60000);
      await note('Not updated since ');
      await s.page.context().unroute('**/admin*');
      await s.page.clock.fastForward(60000);
      await note('');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('acknowledging warnings and errors dims them and takes the mark off the server errors', async () => {
    const s = await launch(t, PHONE);
    try {
      await s.page.goto(`${t.site.url}/admin`);
      const tile = s.page.locator('#live-status .tile', { hasText: 'Server errors' });
      assert.equal(await tile.locator('.dot.critical').count(), 1);
      assert.equal(await s.page.locator('#live-logs tr.acked').count(), 0);
      const line = s.page.locator('#live-status .ack');
      assert.match(await line.textContent(), /Not acknowledged\s+server errors, \d+ in the list/);
      assert.equal(await s.page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, 'wider than the screen');
      await line.getByRole('button', { name: 'Acknowledge' }).click();
      await line.waitFor({ state: 'detached' });
      assert.equal(await tile.locator('.dot.good').count(), 1);
      assert.match(await tile.textContent(), /acknowledged/);
      assert.equal(await s.page.locator('#live-logs tbody tr:not(.acked)').count(), 0);
      // Still so after loading the page again.
      await s.page.reload();
      assert.equal(await s.page.locator('#live-status .ack').count(), 0);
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
