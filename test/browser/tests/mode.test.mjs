// The hidden Informatiker mode: the dish photos as ASCII art the server draws, and the photos
// themselves again without the mode. Nothing on the page turns it on yet, so the tests set it
// in the settings, as setMode in app.js does.
import assert from 'node:assert/strict';
import { test } from 'node:test';
import { inEachBrowser, openSite, waitFor } from './helpers.mjs';

const setMode = (page, mode) => page.evaluate((m) => {
  const settings = JSON.parse(localStorage.getItem('mp') || '{}');
  if (m) settings.mode = m;
  else delete settings.mode;
  localStorage.setItem('mp', JSON.stringify(settings));
}, mode);

// The thumbnails on the first screen, each with whether it has loaded.
const firstThumbs = (page) => page.$$eval('.thumb', (imgs) => imgs
  .filter((img) => img.getBoundingClientRect().top < innerHeight && img.offsetParent)
  .map((img) => ({ src: img.getAttribute('src'), loaded: img.complete && img.naturalWidth > 0 })));

inEachBrowser((t) => {
  test('in the Informatiker mode, the photos show as ASCII art, and without it as photos', async () => {
    const s = await openSite(t);
    try {
      await setMode(s.page, 'informatiker');
      await s.page.reload();
      assert.equal(await s.page.evaluate(() => document.documentElement.dataset.mode), 'informatiker');
      await waitFor(s.page, async () => {
        const imgs = [...document.querySelectorAll('.thumb')]
          .filter((img) => img.getBoundingClientRect().top < innerHeight && img.offsetParent);
        return imgs.length > 0 && imgs.every((img) => /-ascii1\.png$/.test(img.getAttribute('src')) && img.complete && img.naturalWidth > 0);
      }, null, { timeout: 20000 });

      // An opened dish shows its large photo drawn so.
      await s.page.evaluate(() => [...document.querySelectorAll('.dish-row.has-photo')].find((row) => row.offsetParent).click());
      const large = await waitFor(s.page, () => {
        const img = document.querySelector('details[open] .photo');
        return img && !img.hidden && img.complete && img.naturalWidth > 0 && { src: img.getAttribute('src'), width: img.naturalWidth };
      }, null, { timeout: 20000 });
      assert.match(large.src, /-ascii1-large\.png$/);

      await setMode(s.page, '');
      await s.page.reload();
      assert.equal(await s.page.evaluate(() => document.documentElement.dataset.mode), undefined);
      const thumbs = await firstThumbs(s.page);
      assert.ok(thumbs.length > 0 && thumbs.every((img) => /^\/photos\/[0-9a-f]+\.jpg$/.test(img.src)), JSON.stringify(thumbs));
      assert.deepEqual(s.errors, []);
    } finally {
      await s.close();
    }
  });
});
