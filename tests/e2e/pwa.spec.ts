import { Buffer } from 'node:buffer';
import { test, expect, type Page } from '@playwright/test';
const stop = {
    id: 23158,
    name: 'Алтуфьевское шоссе, 38',
    direction: 'В центр, к Отрадному',
    lat: 55.87081,
    lon: 37.584644,
    numbers: ['571'],
};
const watchId = 'a'.repeat(64);
async function mockAPI(page: Page) {
    const calls: string[] = [];
    await page.route('**/api/**', async (route) => {
        const path = new URL(route.request().url()).pathname;
        calls.push(path);
        let data: unknown = {};
        if (path === '/api/me') data = { username: 'test' };
        else if (path === '/api/stops') data = { source: 'Тестовый каталог', stops: [stop] };
        else if (path === '/api/observations') data = [];
        else if (path.startsWith('/api/board/'))
            data = {
                stopId: stop.id,
                fetchedAt: new Date().toISOString(),
                nextAllowed: new Date(Date.now() + 60_000).toISOString(),
                stale: false,
                routes: [
                    {
                        id: 'r',
                        direction: 'd',
                        number: '571',
                        destination: 'Отрадная улица',
                        forecasts: [
                            {
                                arrival: new Date(Date.now() + 600_000).toISOString(),
                                telemetry: true,
                            },
                        ],
                    },
                ],
            };
        await route.fulfill({ json: data });
    });
    return calls;
}
test('map tiles use the canonical OSM host and send only the site origin', async ({ page }) => {
    await mockAPI(page);
    await page.route('https://tile.openstreetmap.org/**', (route) => route.abort());
    await page.goto('/?private=value');
    const tileRequest = page.waitForRequest('https://tile.openstreetmap.org/**');
    await page.locator('#map-toggle').click();
    const request = await tileRequest;
    expect(await request.headerValue('referer')).toBe(`${new URL(page.url()).origin}/`);
});
test('mobile PWA shell installs, caches no personal API, and opens offline', async ({ page, context }) => {
    await mockAPI(page);
    await page.goto('/');
    await expect(page.getByRole('heading', { name: 'Откуда едем?' })).toBeVisible();
    await page.evaluate(() => navigator.serviceWorker.ready);
    await page.waitForFunction(() => !!navigator.serviceWorker.controller);
    const state = await page.evaluate(async () => {
        const keys = await caches.keys();
        const urls = (
            await Promise.all(
                keys.map(async (k) => (await (await caches.open(k)).keys()).map((r) => new URL(r.url).pathname))
            )
        ).flat();
        const manifest = await (await fetch('/manifest.webmanifest')).json();
        return {
            keys,
            urls,
            cachedRedirected: (await caches.match('/index.html'))?.redirected,
            manifest,
            width: document.documentElement.scrollWidth,
            viewport: innerWidth,
        };
    });
    expect(state.keys.some((k) => k.startsWith('buscatcher-go-') && !k.includes('__BUILD'))).toBeTruthy();
    expect(state.urls).toContain('/index.html');
    expect(state.cachedRedirected).toBe(false);
    expect(state.urls.some((u) => u.startsWith('/api/'))).toBeFalsy();
    expect(state.manifest.display).toBe('standalone');
    expect(state.width).toBeLessThanOrEqual(state.viewport);
    await context.setOffline(true);
    await page.reload();
    await expect(page.getByRole('heading', { name: 'BusCatcher', exact: true })).toBeVisible();
});
test('search, checkboxes, theme, open tab and push deep link do not refresh forecasts', async ({ page }) => {
    const calls = await mockAPI(page);
    await page.clock.install();
    await page.goto('/');
    await page.getByRole('button', { name: /Алтуфьевское шоссе/ }).click();
    await page.getByRole('checkbox').check();
    await page.screenshot({ path: test.info().outputPath('mobile-ui.png'), fullPage: true });
    await page.getByRole('button', { name: 'Настройки', exact: true }).click();
    await page.getByLabel('Оформление').selectOption('dark');
    await page.getByRole('button', { name: 'Закрыть настройки' }).click();
    await page.clock.fastForward(10 * 60_000);
    expect(calls.filter((p) => p.startsWith('/api/board/'))).toHaveLength(1);
    await page.goto(`/?observation=${watchId}`);
    await expect(page.getByRole('heading', { name: 'Откуда едем?' })).toBeVisible();
    expect(calls.filter((p) => p.startsWith('/api/board/'))).toHaveLength(1);
});
test('push retry preserves browser subscription and only confirms a saved subscription', async ({ page }) => {
    await mockAPI(page);
    let key = Buffer.alloc(65, 1).toString('base64url');
    let saved = false;
    let attempts = 0;
    await page.addInitScript(() => {
        let subscription: any = null;
        (window as any).subscribeCalls = 0;
        Object.defineProperty(Notification, 'requestPermission', {
            value: async () => 'granted',
        });
        PushManager.prototype.getSubscription = async () => subscription;
        PushManager.prototype.subscribe = async (options) => {
            (window as any).subscribeCalls++;
            subscription = {
                endpoint: 'https://push.example.com/test',
                options: { applicationServerKey: options?.applicationServerKey },
                toJSON: () => ({
                    endpoint: 'https://push.example.com/test',
                    keys: { auth: 'test', p256dh: 'test' },
                }),
                unsubscribe: async () => {
                    subscription = null;
                    return true;
                },
            };
            return subscription;
        };
    });
    await page.route('**/api/push/**', async (route) => {
        const path = new URL(route.request().url()).pathname;
        if (path.endsWith('/key')) return route.fulfill({ json: { publicKey: key } });
        if (path.endsWith('/status')) return route.fulfill({ json: { connected: saved, publicKey: key } });
        attempts++;
        if (attempts === 1) return route.fulfill({ status: 503, body: 'Ошибка сохранения подписки' });
        saved = true;
        return route.fulfill({ json: { ok: true } });
    });
    await page.goto('/');
    await page.getByRole('button', { name: 'Настройки', exact: true }).click();
    await page.getByRole('button', { name: 'Подключить / переподключить', exact: true }).click();
    await expect(page.locator('#settings-status')).toContainText('Ошибка сохранения подписки');
    await expect(page.locator('#push-state')).not.toContainText('подключены на этом устройстве');
    await page.getByRole('button', { name: 'Подключить / переподключить', exact: true }).click();
    await expect(page.locator('#push-state')).toContainText('подключены на этом устройстве');
    expect(await page.evaluate(() => (window as any).subscribeCalls)).toBe(1);
    key = Buffer.alloc(65, 2).toString('base64url');
    // Rotation is only applied by an explicit reconnect, never by a background check.
    await page.getByRole('button', { name: 'Подключить / переподключить', exact: true }).click();
    await expect.poll(() => page.evaluate(() => (window as any).subscribeCalls)).toBe(2);
    await expect(page.locator('#push-state')).toContainText('подключены на этом устройстве');
});
