"""Optional browser regression: python3 tests/theme_browser.py (Playwright + Chromium)."""

import asyncio
import json
from contextlib import asynccontextmanager
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import tempfile

from playwright.async_api import async_playwright, expect

ROOT = Path(__file__).resolve().parents[1]


def fixtures(data):
    shutil.copytree(ROOT / 'examples/themes', data / 'themes')
    paper = data / 'themes/paper-notes'
    manifest = paper / 'theme.json'
    theme = json.loads(manifest.read_text())
    for name in ['first', 'last']:
        (paper / 'assets' / f'{name}.mjs').write_text('''
            export function mount({config}) {
              (window.trace ??= []).push('NAME:' + config.view);
              return () => window.trace.push('leave:NAME');
            }
        '''.replace('NAME', name))
    theme['resources'].insert(0, {'type': 'module', 'path': 'first.mjs'})
    theme['resources'].insert(1, {'type': 'module', 'path': 'missing.mjs'})
    theme['resources'].append({'type': 'module', 'path': 'last.mjs'})
    manifest.write_text(json.dumps(theme))
    # Activation checks file existence. A missing import at runtime is independent.
    (paper / 'assets/missing.mjs').write_text('import "./not-installed.mjs";')
    archive = paper / 'archive.html'
    archive.write_text(archive.read_text().replace('id="top" class="paper-notes"',
                                                  'id="archive" class="paper-notes listing"'))
    for name in ('one', 'two'):
        pkg = data / 'plugins' / name
        pkg.mkdir(parents=True)
        shutil.copy(ROOT / 'examples/plugins/local-playlist/plugin.json', pkg)
        # These cards are only edited; no executable should run.
        exe = pkg / 'local-playlist'
        exe.write_text('#!/bin/sh\nexit 1\n')
        exe.chmod(0o700)


@asynccontextmanager
async def delayed_save(page, path):
    # Hold back a real successful reply, not the request or a simulated timeout.
    arrived, release = asyncio.Event(), asyncio.Event()

    async def hold(route):
        response = await route.fetch()
        assert response.ok, await response.text()
        arrived.set()
        await release.wait()
        await route.fulfill(response=response)

    await page.route('**' + path, hold, times=1)
    try:
        yield lambda: asyncio.wait_for(arrived.wait(), 8)
    finally:
        release.set()


async def editors(context):
    page = await context.new_page()
    await page.goto('/admin/settings?tab=widgets')
    area = page.locator('[data-widget-area="sidebar"]')
    await area.locator('.widget-add select').select_option('author')
    await area.locator('.widget-add button').click()
    title = area.locator('.widget-card input').first
    await title.fill('committed')
    async with delayed_save(page, '/admin/api/widgets') as arrived:
        await page.locator('#widgets-save').click()
        await arrived()
        await expect(title).to_be_disabled()
        await expect(area.locator('.widget-add button')).to_be_disabled()
        await expect(area.locator('.widget-actions button').last).to_be_disabled()
    await expect(title).to_be_enabled()
    await expect(title).to_have_value('committed')
    await title.fill('stale')
    other = await context.new_page()
    await other.goto('/admin/settings?tab=appearance')
    await other.locator('#blog-template-select').select_option('paper-notes')
    async with other.expect_response(lambda r: r.url.endswith('/admin/api/themes') and r.request.method == 'POST') as change:
        await other.locator('#blog-template-enable').click()
    assert (await change.value).ok
    async with page.expect_response('**/admin/api/widgets') as save:
        await page.locator('#widgets-save').click()
    assert (await save.value).status == 409
    await expect(title).to_have_value('stale')
    await expect(page.locator('#widgets-save')).to_be_disabled()
    state = await (await context.request.get('/admin/api/widgets')).json()
    assert state['theme'] == 'paper-notes' and state['widgets']['sidebar'][0]['title'] == 'committed'
    await page.locator('#tab-plugins').click()
    cards = page.locator('#plugins-list .plugin-card')
    one, two = cards.nth(0), cards.nth(1)
    await one.locator('input[type=text]').fill('source A')
    async with delayed_save(page, '/admin/api/plugins/one') as arrived:
        await one.locator('.save-button').click()
        await arrived()
        await expect(one.locator('input[type=password]')).to_be_disabled()
        await expect(one.locator('input[type=checkbox]').first).to_be_disabled()
        await two.locator('input[type=text]').fill('unsaved B')
        await two.locator('input[type=password]').fill('unsaved value')
    await expect(one.locator('input[type=password]')).to_be_enabled()
    await expect(two.locator('input[type=text]')).to_have_value('unsaved B')
    await expect(two.locator('input[type=password]')).to_have_value('unsaved value')
    await expect(two.locator('.save-button')).to_be_enabled()
    print('PASS delayed widget/plugin replies, independent drafts, two-tab theme conflict')


async def navigation(browser, base, context):
    path = '/admin/api/themes/paper-notes/settings'
    state = await (await context.request.get(path)).json()
    state['values']['audioURL'] = '/fixture.ogg'
    assert (await context.request.put(path, data={'revision': state['revision'], 'values': state['values']})).ok
    page = await context.new_page()
    await page.goto('/')
    await page.wait_for_function('window.OBTheme && window.trace?.length === 2')
    await page.locator('[data-mode]').click()
    await page.locator('[data-size]').click()
    await page.evaluate('''() => {
      document.body.classList.add('runtime');
      window.player = document.querySelector('audio');
      window.prefs = [document.documentElement.dataset.theme, document.documentElement.style.cssText];
    }''')
    expected = ['first:index', 'last:index']

    async def check(view):
        archive = view == 'archive'
        expected.extend(['leave:first', 'leave:last', 'first:' + view, 'last:' + view])
        await page.wait_for_function('n => window.trace?.length >= n', arg=len(expected))
        assert await page.evaluate('window.trace') == expected
        assert await page.evaluate('document.body.classList.contains("listing")') == archive
        assert await page.evaluate('document.body.id') == ('archive' if archive else 'top')
        assert await page.evaluate('''document.body.classList.contains('runtime') && window.player &&
          player === document.querySelector('audio') && prefs[0] === document.documentElement.dataset.theme &&
          prefs[1] === document.documentElement.style.cssText''')

    await page.locator('a[href="/archives"]').first.click()
    await check('archive')
    await page.go_back()
    await check('index')
    await page.go_forward()
    await check('archive')
    await page.locator('a[href="/archives#tags"]').click()
    await page.wait_for_url('**/archives#tags')
    assert await page.evaluate('window.trace') == expected
    native = await browser.new_page(base_url=base, java_script_enabled=False)
    await native.goto('/')
    await native.locator('a[href="/archives"]').first.click()
    await expect(native.locator('body#archive.listing')).to_have_count(1)
    print('PASS independent modules, cleanup, back/forward, body, anchor, preferences, player, no JS')


async def run(base, notes):
    async with async_playwright() as pw:
        browser = await pw.chromium.launch()
        print('Chromium', browser.version)
        context = await browser.new_context(base_url=base)
        context.set_default_timeout(8000)
        errors = []
        context.on('page', lambda page: page.on('pageerror', lambda err: errors.append(str(err))))
        password = secrets.token_urlsafe(16)
        for path, body in [('/install/api/configure', dict(mode='existing', vault=str(notes), password=password, confirmation=password)),
                           ('/admin/api/login', dict(password=password)), ('/admin/api/themes', dict(id='plain-journal'))]:
            response = await context.request.post(path, data=body)
            assert response.ok, await response.text()
        await editors(context)
        await navigation(browser, base, context)
        assert not errors, errors
        await browser.close()


if __name__ == '__main__':
    with tempfile.TemporaryDirectory(prefix='obblog-browser-') as tmp:
        root = Path(tmp)
        data, notes, binary = root / 'data', root / 'notes', root / 'obblog'
        notes.mkdir()
        fixtures(data)
        subprocess.run(['go', 'build', '-o', binary, '.'], cwd=ROOT, check=True)
        with socket.socket() as sock:
            sock.bind(('127.0.0.1', 0))
            address = '127.0.0.1:' + str(sock.getsockname()[1])
        with subprocess.Popen([binary, '-data', data, '-addr', address], stderr=subprocess.PIPE) as proc:
            try:
                assert b'OB Vault:' in proc.stderr.readline()
                asyncio.run(run('http://' + address, notes))
            finally:
                proc.terminate()
