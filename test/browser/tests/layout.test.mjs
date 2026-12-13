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
});
