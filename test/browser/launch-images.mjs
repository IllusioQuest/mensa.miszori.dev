// Renders the launch images (internal/web/static/launch/) from docs/launch-image.html: what an
// iPhone shows while the site, added to the home screen, starts. iOS only shows one whose size
// is exactly the screen's, in pixels, so there is one per iPhone screen size, in portrait, and
// for light and dark mode. The server links every image in the folder, reading the size from
// its name (see launchImages in server.go).
//
// Run it again when the design changes or a new iPhone brings a new screen size:
//   npm run launch-images   # CHROME_PATH=/path/to/chrome npm run launch-images
import { mkdirSync, readdirSync, rmSync } from 'node:fs';
import { chromium } from 'playwright-core';

const repo = new URL('../../', import.meta.url);
const source = new URL('docs/launch-image.html', repo).href;
const folder = new URL('internal/web/static/launch/', repo).pathname;

// The iPhone screens, in points (CSS pixels) and pixels per point, portrait.
const SCREENS = [
  [375, 667, 2], // SE (2nd and 3rd generation), 8
  [414, 736, 3], // 8 Plus
  [375, 812, 3], // X, XS, 11 Pro, 12 mini, 13 mini
  [414, 896, 2], // XR, 11
  [414, 896, 3], // XS Max, 11 Pro Max
  [390, 844, 3], // 12, 12 Pro, 13, 13 Pro, 14, 16e
  [428, 926, 3], // 12 Pro Max, 13 Pro Max, 14 Plus
  [393, 852, 3], // 14 Pro, 15, 15 Pro, 16
  [430, 932, 3], // 14 Pro Max, 15 Plus, 15 Pro Max, 16 Plus
  [402, 874, 3], // 16 Pro, 17, 17 Pro
  [440, 956, 3], // 16 Pro Max, 17 Pro Max
  [420, 912, 3], // Air
];

const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || '/usr/bin/google-chrome' });
rmSync(folder, { recursive: true, force: true });
mkdirSync(folder, { recursive: true });
for (const [width, height, scale] of SCREENS) {
  for (const colorScheme of ['light', 'dark']) {
    const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: scale, colorScheme });
    await page.goto(source);
    await page.evaluate(() => document.fonts.ready);
    await page.screenshot({ path: `${folder}${width}x${height}x${scale}-${colorScheme}.png` });
    await page.close();
  }
}
await browser.close();
console.log(`${readdirSync(folder).length} images in ${folder}`);
