// The console on a phone: the menu is short and every address it does not
// have is the monitor list, what fails is in sight when the list opens, and
// the controls can be reached.
//
//   go build -o bin/unagikuma ./cmd/unagikuma && node e2e/phone.cjs bin/unagikuma
//
// Needs the same browser as editor.cjs.
'use strict';
const assert = require('node:assert');
const http = require('node:http');
const { base, run, fail } = require('./lib.cjs');

const WIDTH = 390, HEIGHT = 844;

(async () => {
  const web = http.createServer((q, r) => { r.statusCode = q.url.startsWith('/bad') ? 503 : 200; r.end('ok'); }).listen(0, '127.0.0.1');
  await new Promise((r) => web.once('listening', r));
  const url = 'http://127.0.0.1:' + web.address().port;
  const conf = '$FILE revision=2026010101 interval=3s retry=1s timeout=1s attempts=1\n$SET engine.first-round-delay=0s localnet.gateway-monitors=off\n' +
    Array.from({ length: 12 }, (_, i) => `ok${i} IN HTTP ${url}/ok/${i} title="Service ${i}" group=team${i % 3} tags=site:bj\n`).join('') +
    Array.from({ length: 3 }, (_, i) => `bad${i} IN HTTP ${url}/bad/${i} title="Broken ${i}" group=team${i}\n`).join('') +
    `turned IN HTTP ${url}/ok/x title="Imported" keyword=fatal absent=yes\n`;
  await run(conf, async ({ page, step }) => {
    // Four monitors fail, and each has its problem.
    for (let i = 0, n = 0; n !== 4; i++) {
      assert.ok(i < 40, n + ' problems are open, not 4');
      await page.waitForTimeout(500);
      n = await page.evaluate(async () => (await (await fetch('api/v1/incidents?state=unhandled')).json()).items.length);
    }
    await page.setViewportSize({ width: WIDTH, height: HEIGHT });
    const open = async (hash) => { await page.goto('about:blank'); await page.goto(base + '/' + hash); await page.waitForSelector('.page'); };
    const at = () => page.evaluate(() => location.hash);
    const sideways = () => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);

    await step('the menu is short, and what it does not have is the monitor list', async () => {
      const id = await page.evaluate(async () => (await (await fetch('api/v1/incidents?state=unhandled')).json()).items[0].id);
      for (const hash of ['#/', '#/problems', '#/incidents/' + id, '#/expiry', '#/events', '#/config/edit', '#/nodes']) {
        await open(hash);
        await page.waitForSelector('.mon-table tbody tr');
        assert.equal(await at(), '#/monitors', hash + ' went elsewhere');
      }
      await page.locator('.side-toggle').click();
      const menu = page.locator('.side.open .nav a');
      await menu.first().waitFor();
      assert.deepEqual(await menu.evaluateAll((l) => l.map((a) => a.getAttribute('href'))), ['#/monitors', '#/alerts', '#/settings']);
    });
    await step('a monitor and a settings tab open by their address', async () => {
      for (const [hash, sel] of [['#/monitors/bad1', '.mon-hero'], ['#/settings/registration', 'textarea.ltr.mono']]) {
        await open(hash);
        await page.locator(sel).first().waitFor();
        await page.waitForTimeout(300);
        assert.equal(await at(), hash, hash + ' went elsewhere');
      }
      assert.ok(await sideways() <= 0, 'the page scrolls sideways');
    });
    // The two gateways a server adds are at the head of the list; a scratch
    // server may have none, so the list is given one that is fine.
    await page.route(/\/api\/v1\/monitors\?/, async (route) => {
      const r = await route.fetch(), body = await r.json();
      if (body.items) body.items.unshift({ ...body.items.find((x) => x.status === 'ok'), name: 'lan-gateway', title: 'LAN gateway' });
      await route.fulfill({ response: r, json: body });
    });
    for (const lang of ['en', 'de', 'ru', 'ar']) {
      await step(`what fails is in sight at once (${lang})`, async () => {
        await page.evaluate((l) => localStorage.setItem('unagikuma.lang', l), lang);
        await open('#/monitors');
        await page.waitForSelector('.mon-table tbody tr.critical');
        const first = await page.locator('.mon-table tbody tr').first();
        assert.match(await first.getAttribute('class'), /critical/, 'the list starts with ' + await first.innerText());
        // Without the notice about the import, which this configuration asks for.
        const banner = await page.locator('.main > .page .banner').evaluateAll((l) => l.reduce((h, b) => h + b.closest('.page').getBoundingClientRect().height, 0));
        const top = (await first.boundingBox()).y - banner;
        console.log(`     the first failure is at ${Math.round(top)} of ${HEIGHT}`);
        assert.ok(top < HEIGHT / 3, `the first failure is at ${top} of ${HEIGHT}`);
        assert.ok(await sideways() <= 0, 'the page scrolls sideways');
        const add = await page.locator('.mon-head > .btn.primary').boundingBox();
        assert.ok(add.x >= 0 && add.x + add.width <= WIDTH, 'the add button is out of sight: ' + JSON.stringify(add));
      });
    }
    await step('the controls work', async () => {
      await page.evaluate(() => localStorage.setItem('unagikuma.lang', 'en'));
      await open('#/monitors');
      await page.getByRole('button', { name: 'Quick add' }).click();
      const box = await page.locator('.modal').boundingBox();
      assert.ok(box.x >= 0 && box.x + box.width <= WIDTH, 'the dialog is cut off');
      await page.keyboard.press('Escape');
      await page.locator('.modal').waitFor({ state: 'detached' });
      await page.locator('.filters .chip', { hasText: 'OK' }).click();
      await page.waitForFunction(() => !document.querySelector('.mon-table tbody tr.critical'));
      await page.locator('.mon-head a[href="#/monitors/new"]').click(); // moved sideways into sight
      await page.waitForSelector('form.card');
    });
    await step('a check that an old import turned around is named', async () => {
      await open('#/monitors');
      const banner = page.locator('.banner', { hasText: '1 imported check may be the wrong way round' });
      await banner.waitFor();
      assert.equal(await banner.locator('a').count(), 0, 'the page it would open is not on a phone');
      await page.setViewportSize({ width: 1280, height: 800 });
      await banner.locator('a').click();
      await page.getByText('replace both options with absent="fatal"').waitFor();
    });
  });
  web.close();
})().catch(fail);
