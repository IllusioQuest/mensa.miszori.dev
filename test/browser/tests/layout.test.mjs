// How a day is laid out once shown: the columns on wide screens (placeCards in app.js), the
// top bar, and the photos on the first screen.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { DESKTOP, inEachBrowser, openSite, switchTo } from './helpers.mjs';

// The columns: how many, how many cards in each, and how tall each is.
const columns = (page) => page.$$eval('#canteens > .column', (cols) => cols.map((col) => ({
  cards: col.querySelectorAll('.canteen:not([hidden])').length,
  height: [...col.querySelectorAll('.canteen:not([hidden])')].reduce((sum, card) => sum + card.offsetHeight, 0),
  tallest: Math.max(0, ...[...col.querySelectorAll('.canteen:not([hidden])')].map((card) => card.offsetHeight)),
})));

inEachBrowser((t) => {
  test('on a wide screen, the cards are shared out over the columns, also after a switch', async () => {
    const s = await openSite(t, DESKTOP);
    try {
      for (const day of [null, s.days[1], s.days[2]]) {
        if (day) await switchTo(s.page, day);
        const cols = await columns(s.page);
        const shown = await s.page.$$eval('.canteen:not([hidden])', (cards) => cards.length);
        assert.equal(cols.length, 3, `${cols.length} columns at ${DESKTOP.viewport.width}px`);
        assert.equal(cols.reduce((sum, col) => sum + col.cards, 0), shown, 'a card is missing from the columns');
        assert.ok(cols.every((col) => col.cards > 0), `an empty column: ${JSON.stringify(cols)}`);
        // Each card goes to the shortest column, so no column is longer than another by more
        // than its tallest card.
        const heights = cols.map((col) => col.height);
        assert.ok(Math.max(...heights) - Math.min(...heights) <= Math.max(...cols.map((col) => col.tallest)), `unbalanced: ${JSON.stringify(cols)}`);
      }
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('the cards are shared out again when the window gets wider', async () => {
    const s = await openSite(t, DESKTOP);
    try {
      await s.page.setViewportSize({ width: 2000, height: 900 });
      await s.page.waitForFunction(() => document.querySelectorAll('#canteens > .column').length === 4);
      await s.page.setViewportSize({ width: 600, height: 900 });
      await s.page.waitForFunction(() => document.querySelectorAll('#canteens > .column').length === 0
        && document.querySelectorAll('#canteens > .canteen').length > 0);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('what sticks under the top bar knows its height, also after a switch', async () => {
    const s = await openSite(t);
    try {
      const offset = () => s.page.evaluate(() => ({
        offset: parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--bar-offset')),
        bar: document.getElementById('topbar').offsetHeight,
      }));
      let { offset: before, bar } = await offset();
      assert.equal(before, bar);
      await switchTo(s.page, s.days[1]);
      ({ offset: before, bar } = await offset());
      assert.equal(before, bar);
      // A taller bar (the search bar turned on) is noticed.
      await s.page.evaluate(() => { document.getElementById('topbar').style.paddingBottom = '40px'; });
      await s.page.waitForFunction(() => parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--bar-offset'))
        === document.getElementById('topbar').offsetHeight);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('after a switch, the photos on the first screen are there when the menus show', async () => {
    const s = await openSite(t);
    try {
      await switchTo(s.page, s.days[1]);
      const missing = await s.page.$$eval('.thumb', (imgs) => imgs.filter((img) => img.offsetParent
        && img.getBoundingClientRect().top < innerHeight && !(img.complete && img.naturalWidth > 0)).length);
      assert.equal(missing, 0, `${missing} photos on the first screen not loaded`);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('an opened dish shows its large photo, 828 pixels wide', async () => {
    const s = await openSite(t);
    try {
      // The first dish with a photo of the meal shown (lunch or dinner, by the time of day).
      await s.page.evaluate(() => [...document.querySelectorAll('.dish-row.has-photo')].find((row) => row.offsetParent).click());
      const photo = await s.page.waitForFunction(() => {
        const img = document.querySelector('details[open] .photo');
        return img && img.complete && img.naturalWidth > 0 && { src: new URL(img.src).pathname, width: img.naturalWidth };
      }, null, { timeout: 10000 });
      const { src, width } = await photo.jsonValue();
      assert.match(src, /^\/photos\/[0-9a-f]+-large3\.jpg$/);
      assert.equal(width, 828);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  // Opening a dish while one below it is open: the one below starts closing where it is, its
  // large photo, name and details where they were, and only then moves down as the upper one
  // grows.
  test('opening a dish above the open one, the open one starts closing where it is', async () => {
    const s = await openSite(t);
    try {
      await s.page.evaluate(() => {
        const rows = [...document.querySelectorAll('.dish-row.has-photo')].filter((r) => r.offsetParent);
        [window.upper, window.lower] = rows;
        window.lower.click();
      });
      await s.page.waitForFunction(() => window.lower.parentElement.matches('[open].expanded') && !window.lower.parentElement.getAttribute('style'));
      const moved = await s.page.evaluate(() => new Promise((resolve) => {
        // Where the lower dish's large photo and details are on the page, before the tap and in
        // the first frame of its closing.
        const lower = window.lower.parentElement;
        const at = (el) => el.getBoundingClientRect().top + scrollY;
        const photo = at(lower.querySelector('.photo'));
        const detail = at(lower.querySelector('.dish-detail'));
        const name = at(lower.querySelector('.dish-name'));
        const sample = () => {
          if (!lower.classList.contains('closing')) {
            requestAnimationFrame(sample);
            return;
          }
          const copy = lower.querySelector('img:not([class])'); // the large photo, shrinking
          resolve({
            photo: Math.abs(at(copy) - photo),
            detail: Math.abs(at(lower.querySelector('.dish-detail')) - detail),
            name: Math.abs(at(lower.querySelector('.dish-name')) - name),
          });
        };
        window.upper.click();
        requestAnimationFrame(sample);
      }));
      assert.ok(moved.photo < 2 && moved.detail < 2 && moved.name < 2, `moved at the start: ${JSON.stringify(moved)}`);
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('an opened dish loses the divider above it only when it shows its large photo', async () => {
    const s = await openSite(t);
    try {
      // Two dishes shown with a photo (not the first, which never has a divider); the second
      // without it, as when its photo failed (see dropPhoto in app.js). Not every meal has a
      // dish without a photo on the test site.
      await s.page.evaluate(() => {
        const rows = [...document.querySelectorAll('.dish-row.has-photo')]
          .filter((r) => r.offsetParent && !r.closest('.dish').matches(':first-child, .first-shown'));
        [window.withPhoto, window.withoutPhoto] = rows;
        window.withoutPhoto.classList.remove('has-photo');
        for (const img of window.withoutPhoto.querySelectorAll('.thumb, .photo')) img.remove();
      });
      // The divider above an opened dish, once it opened (with its large photo, if it has one)
      // and the divider faded.
      const divider = async (withPhoto) => {
        await s.page.evaluate((withPhoto) => (withPhoto ? window.withPhoto : window.withoutPhoto).click(), withPhoto);
        await s.page.waitForFunction((withPhoto) => {
          const details = (withPhoto ? window.withPhoto : window.withoutPhoto).parentElement;
          return details.open && details.classList.contains('expanded') === withPhoto && !details.getAttribute('style');
        }, withPhoto, { timeout: 5000 });
        await new Promise((resolve) => setTimeout(resolve, 500)); // the divider fades
        const color = await s.page.evaluate((withPhoto) => getComputedStyle((withPhoto ? window.withPhoto : window.withoutPhoto).closest('.dish')).borderTopColor, withPhoto);
        await s.page.evaluate((withPhoto) => (withPhoto ? window.withPhoto : window.withoutPhoto).click(), withPhoto); // closed again
        await s.page.waitForFunction(() => !document.querySelector('.dish details[open]'), null, { timeout: 5000 });
        return color;
      };
      assert.notEqual(await divider(false), 'rgba(0, 0, 0, 0)', 'a dish without a photo lost its divider');
      assert.equal(await divider(true), 'rgba(0, 0, 0, 0)', 'a dish with its large photo kept its divider');
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  // The row of a closing dish: shown all along, as the dish shrinks back into it. Its details
  // stay where they were as the dish shrinks over them.
  test('a closing dish shows its row all along, its details stay, and it leaves nothing behind', async () => {
    const s = await openSite(t);
    try {
      await s.page.evaluate(() => { window.row = [...document.querySelectorAll('.dish-row.has-photo')].find((row) => row.offsetParent); window.row.click(); });
      await s.page.waitForFunction(() => window.row.parentElement.matches('[open].expanded') && !window.row.parentElement.style.height);
      const { faintest, moved } = await s.page.evaluate(() => new Promise((resolve) => {
        // Every frame until closed: the lowest opacity of the row's name, the row and the dish,
        // and how far the details moved, while still shown.
        const parts = [window.row.querySelector('.dish-name'), window.row, window.row.parentElement];
        const detail = window.row.parentElement.querySelector('.dish-detail');
        const from = detail.getBoundingClientRect().top;
        let lowest = 1;
        let most = 0;
        const start = performance.now();
        const sample = () => {
          for (const part of parts) lowest = Math.min(lowest, Number(getComputedStyle(part).opacity));
          if (window.row.parentElement.open) most = Math.max(most, Math.abs(detail.getBoundingClientRect().top - from));
          if (performance.now() - start < 800) requestAnimationFrame(sample);
          else resolve({ faintest: lowest, moved: most });
        };
        window.row.click();
        requestAnimationFrame(sample);
      }));
      assert.equal(faintest, 1, 'the row faded');
      assert.ok(moved < 1, `the details moved ${moved}px`);
      const left = await s.page.evaluate(() => {
        const details = window.row.parentElement;
        return { open: details.open, classes: details.className, style: details.getAttribute('style') || '', copies: details.querySelectorAll('img:not([class])').length };
      });
      assert.deepEqual(left, { open: false, classes: '', style: '', copies: 0 });
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });

  test('a dish whose large photo is slow opens within a second, and the photo grows in when it comes', async () => {
    const s = await openSite(t);
    try {
      // The large photo isn't saved yet, and comes after 2.5 s.
      await s.page.evaluate(async () => {
        window.row = [...document.querySelectorAll('.dish-row.has-photo')].find((row) => row.offsetParent);
        await (await caches.open('mp-photos')).delete(new URL(window.row.querySelector('.photo').dataset.src, location.href).href);
      });
      await t.site.mode('photodelay=2500');
      await s.page.evaluate(() => window.row.click());
      await new Promise((resolve) => setTimeout(resolve, 400));
      assert.equal(await s.page.evaluate(() => window.row.classList.contains('loading-photo')), true, 'the thumbnail doesn\'t pulse');
      await s.page.waitForFunction(() => window.row.parentElement.open, null, { timeout: 2000 });
      assert.equal(await s.page.evaluate(() => window.row.parentElement.classList.contains('expanded')), false);
      assert.equal(await s.page.evaluate(() => window.row.classList.contains('loading-photo')), false);
      await s.page.waitForFunction(() => window.row.parentElement.classList.contains('expanded'), null, { timeout: 5000 });
      await s.page.waitForFunction(() => !window.row.parentElement.getAttribute('style'), null, { timeout: 2000 });
      assert.deepEqual(s.errors, []);
    } finally {
      await t.site.mode();
      await s.close();
    }
  });
});
