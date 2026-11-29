import assert from 'node:assert/strict';
import { mkdir } from 'node:fs/promises';
import { chromium } from 'playwright';

const address = new URL('/prio?cutoff=2026-11-20T10%3A00%3A00Z', process.argv[2]);
const browser = await chromium.launch({ headless: process.env.PRIO_TEST_HEADED !== '1' });

try {
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  page.setDefaultTimeout(8000);
  const errors = [];
  page.on('pageerror', error => errors.push(error.message));
  const shared = page.locator('[data-prio-shared-controls]');
  const cutoff = shared.getByLabel('Stichtag', { exact: true });
  const overview = page.getByTestId('prio-filters');
  const preset = overview.getByLabel('Jira-Filter');
  const changedSince = overview.getByLabel('Nur seit Stichtag');
  const level = shared.locator('label[for=prio-level-unparented]');
  const settled = () => page.locator('#prio-panel:not(.htmx-settling) [data-prio-agenda]').waitFor();

  async function expectKeys(selector, field, ids) {
    const actual = await page.locator(selector).evaluateAll((rows, attr) => rows.map(row => row.getAttribute(attr)).sort(), field);
    assert.deepEqual(actual, ids.map(id => 'DCAI-' + id).sort(), page.url());
  }
  const rows = ids => expectKeys('[data-testid="prio-row"]', 'data-key', ids);
  const queue = ids => expectKeys('[data-prio-queue-key]', 'data-prio-queue-key', ids);
  const has = (key, value) => page.waitForURL(url => url.searchParams.get(key) === value);
  const selectedTicket = page.locator('[data-prio-agenda]');
  const queueLink = key => page.locator(`[data-prio-queue-key="${key}"]`);
  const card = key => queueLink(key).locator('..');
  const assertSelected = async key => {
    await has('ticket', key);
    await settled();
    assert.equal(await selectedTicket.getAttribute('data-ticket'), key);
    assert.equal(await queueLink(key).getAttribute('aria-current'), 'true');
  };
  const clickCard = async (key, area) => {
    const target = area === 'padding' ? card(key) : card(key).locator('p').first();
    await target.scrollIntoViewIfNeeded();
    const { x, y, width, height } = await target.boundingBox();
    await page.mouse.click(area === 'padding' ? x + width - 4 : x + 4, y + (area === 'padding' ? 4 : height / 2));
    await assertSelected(key);
  };
  const assertHiddenFallbacks = async () => {
    for (const selector of ['#prio-level-controls', '#prio-filter-controls']) {
      const form = page.locator(selector);
      assert.doesNotMatch(await form.textContent(), /<button\b/, selector);
      const fallback = form.locator('button[type="submit"]');
      assert.equal(await fallback.count(), 1, selector);
      assert.equal(await fallback.isVisible(), false, selector);
    }
  };

  await page.goto(address.href);
  await page.locator('[data-testid="prio-row"]').first().waitFor();
  await preset.locator('option[value="42"]').waitFor({ state: 'attached' });
  await rows([1, 2, 4, 6]);
  await overview.locator('summary').click();
  await assertHiddenFallbacks();
  assert.deepEqual(await preset.locator('option').evaluateAll(options => options.map(option => option.value)), ['all', '42']);
  assert.equal(await overview.locator('input[name=level]:not([type=hidden])').count(), 0);
  assert.equal(await shared.getByRole('button').count(), 0);
  assert.equal(await page.getByRole('link', { name: 'Stichtag im Link speichern' }).count(), 0);

  await changedSince.check();
  await has('period', 'since');
  await settled();
  await rows([1, 4, 6]);

  await level.click();
  await has('level', 'unparented');
  await settled();
  await assertHiddenFallbacks();
  await rows([1, 3, 4, 5, 6, 9]);

  await preset.selectOption('42');
  await has('preset', '42');
  await settled();
  await rows([1, 3, 4, 5, 9]);

  const historyLength = await page.evaluate(() => history.length);
  await cutoff.fill('2026-11-20T13:00');
  await has('cutoff', '2026-11-20T12:00:00Z');
  await page.getByTestId('prio-no-match').waitFor();
  await rows([]);
  assert.equal(await page.evaluate(() => history.length), historyLength);
  await cutoff.fill('2026-11-20T11:00');
  await cutoff.blur();
  await has('cutoff', '2026-11-20T10:00:00Z');
  await settled();
  await rows([1, 3, 4, 5, 9]);

  const evidence = process.env.PRIO_TEST_EVIDENCE;
  if (evidence) {
    await mkdir(evidence, { recursive: true });
    await page.screenshot({ path: evidence + '/step-0.png' });
  }
  for (const [step, ids] of [['epic-check', [2, 6]], ['done', [4, 5]], ['new', [1, 3, 6, 9]], ['backlog', [1, 3, 6, 9]]]) {
    await page.locator('[data-prio-step=' + step + ']').click();
    await has('step', step);
    await settled();
    assert.equal(await shared.isVisible(), true);
    assert.equal(await overview.count(), 0);
    const params = new URL(page.url()).searchParams;
    assert.equal(params.get('level'), 'unparented');
    assert.equal(params.get('cutoff'), '2026-11-20T10:00:00Z');
    assert.equal(params.has('period') || params.has('preset'), false);
    await queue(ids);
    const current = await selectedTicket.getAttribute('data-ticket');
    const alternate = ids.map(id => 'DCAI-' + id).find(key => key !== current);
    await clickCard(alternate, 'padding');
    await clickCard(current, 'meta');
    if (step === 'epic-check') {
      for (const id of ids) assert.match(await card('DCAI-' + id).innerText(), /1 Kind in Arbeit → In Arbeit/);
    }
    if (evidence && step === 'done') await page.screenshot({ path: evidence + '/step-2.png' });
  }

  await page.context().route('https://jira.example/**', route => route.fulfill({ body: 'Jira ticket' }));
  const selected = await selectedTicket.getAttribute('data-ticket');
  const jiraKey = ['DCAI-1', 'DCAI-3'].find(key => key !== selected);
  const popupPromise = page.waitForEvent('popup');
  await card(jiraKey).getByRole('link', { name: jiraKey + ' in Jira öffnen' }).click();
  const popup = await popupPromise;
  await popup.waitForURL('https://jira.example/browse/' + jiraKey);
  await popup.close();
  await assertSelected(selected);

  await page.keyboard.press('Tab');
  await queueLink(jiraKey).focus();
  assert.equal(await card(jiraKey).evaluate(el => getComputedStyle(el).outlineWidth), '2px');
  assert.equal(await queueLink(jiraKey).evaluate(el => getComputedStyle(el).outlineStyle), 'none');
  await page.keyboard.press('Enter');
  await assertSelected(jiraKey);
  await page.getByText('Ticket bearbeiten', { exact: true }).click();
  await page.getByLabel('Priorität', { exact: true }).selectOption('High');
  await page.getByRole('button', { name: 'Priorität speichern' }).click();
  await card(jiraKey).getByText(/Triage · High/).waitFor();
  await assertSelected(jiraKey);

  // Simulate an open tab whose JavaScript predates the revision header.
  await page.evaluate(() => { window.prioPreviousDocument = true; });
  await page.route(url => url.pathname === '/prio' && url.searchParams.get('step') === 'overview', async route => {
    const headers = { ...route.request().headers() };
    delete headers['x-prio-agenda-revision'];
    await route.continue({ headers });
  }, { times: 1 });
  const navigation = page.waitForEvent('framenavigated', { predicate: frame => frame === page.mainFrame() });
  await page.locator('[data-prio-step=overview]').click();
  await navigation;
  await page.waitForLoadState('domcontentloaded');
  assert.equal(await page.evaluate(() => window.prioPreviousDocument), undefined);
  await has('preset', '42');
  await has('period', 'since');
  await has('level', 'unparented');
  await page.locator('[data-testid="prio-row"]').first().waitFor();
  await rows([1, 3, 4, 5, 9]);
  assert.deepEqual(errors, []);

  const noScript = await browser.newPage({ javaScriptEnabled: false });
  await noScript.goto(address.href);
  await noScript.locator('label[for=prio-level-unparented]').click();
  await noScript.getByRole('button', { name: 'Ebene übernehmen' }).click();
  assert.equal(new URL(noScript.url()).searchParams.get('level'), 'unparented');
  assert.equal(await noScript.getByTestId('prio-row').count(), 7);

  await noScript.getByTestId('prio-filters').locator('summary').click();
  await noScript.getByLabel('Nur seit Stichtag').check();
  await noScript.getByRole('button', { name: 'Filter übernehmen' }).click();
  const fallbackParams = new URL(noScript.url()).searchParams;
  assert.equal(fallbackParams.get('level'), 'unparented');
  assert.equal(fallbackParams.get('period'), 'since');
  assert.equal(await noScript.getByTestId('prio-row').count(), 6);
  await noScript.close();

  console.log('Prio browser results passed for filters, fallbacks, all five steps, card selection, Jira links, priority editing, and a stale-client reload.');
} finally {
  await browser.close();
}
