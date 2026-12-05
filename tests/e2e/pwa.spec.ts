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
    await page.getByRole('button', { name: 'Добавить поездку', exact: true }).click();
    await page.locator('#map-toggle').click();
    const request = await tileRequest;
    expect(await request.headerValue('referer')).toBe(`${new URL(page.url()).origin}/`);
});
test('mobile PWA shell installs, caches no personal API, and opens offline', async ({ page, context }) => {
    await mockAPI(page);
    await page.goto('/');
    await expect(page.getByRole('heading', { name: 'Мои поездки' })).toBeVisible();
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
    await page.getByRole('button', { name: 'Добавить поездку', exact: true }).click();
    await page.getByRole('button', { name: /Алтуфьевское шоссе/ }).click();
    await page.getByRole('checkbox').check();
    await page.screenshot({ path: test.info().outputPath('mobile-ui.png'), fullPage: true });
    await page.getByRole('button', { name: 'Настройки', exact: true }).click();
    await page.getByLabel('Оформление').selectOption('dark');
    await page.getByRole('button', { name: 'Закрыть настройки' }).click();
    await page.clock.fastForward(10 * 60_000);
    expect(calls.filter((p) => p.startsWith('/api/board/'))).toHaveLength(1);
    await page.goto(`/?observation=${watchId}`);
    await expect(page.getByRole('heading', { name: 'Мои поездки' })).toBeVisible();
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

test('dashboard shows the best cached bus, alternatives and multiple trips without loading boards', async ({
    page,
}) => {
    const calls = await mockAPI(page);
    const now = Date.now();
    const candidate = (minutes: number) => ({
        number: '571',
        destination: 'Отрадное',
        arrival: new Date(now + (minutes + 7) * 60000).toISOString(),
        departure: new Date(now + minutes * 60000).toISOString(),
        prepareAt: new Date(now + (minutes - 2) * 60000).toISOString(),
    });
    await page.route('**/api/observations', (route) =>
        route.fulfill({
            json: [
                {
                    id: watchId,
                    stopId: stop.id,
                    status: 'active',
                    target: candidate(5).departure,
                    start: new Date(now).toISOString(),
                    end: candidate(20).departure,
                    nextCheckAt: new Date(now + 3600000).toISOString(),
                    routes: ['r/d'],
                    numbers: ['571'],
                    prepare: 2,
                    walk: 4,
                    margin: 3,
                    fetchedAt: new Date(now).toISOString(),
                    stale: false,
                    candidates: [candidate(5), candidate(12)],
                },
                {
                    id: 'b'.repeat(64),
                    stopId: stop.id,
                    status: 'active',
                    target: new Date(now + 86400000).toISOString(),
                    nextCheckAt: new Date(now + 86400000).toISOString(),
                    routes: ['r/d'],
                    numbers: ['571'],
                    stale: true,
                    candidates: [],
                },
            ],
        })
    );
    await page.clock.install();
    await page.goto('/');
    await expect(page.locator('#next-trip')).toContainText('571');
    await expect(page.locator('#next-trip')).toContainText('Выходить');
    await expect(page.locator('#alternatives')).toContainText('7 мин позже');
    await expect(page.locator('#observations .watch')).toHaveCount(2);
    await page.screenshot({ path: test.info().outputPath('dashboard-mobile.png'), fullPage: true });
    await page.clock.fastForward(2 * 60000);
    await expect(page.locator('#next-trip')).toContainText('Прогноз устарел');
    expect(calls.filter((p) => p.startsWith('/api/board/'))).toHaveLength(0);
});

test('mobile controls fit narrow screens in both themes', async ({ page }) => {
    // WebKit's service-worker routing bypasses Playwright's API fixtures; this test only checks layout.
    await page.addInitScript(() => {
        delete (Object.getPrototypeOf(navigator) as any).serviceWorker;
    });
    await mockAPI(page);
    await page.goto('/');
    await page.getByRole('button', { name: 'Добавить поездку', exact: true }).click();
    await page.getByRole('button', { name: /Алтуфьевское шоссе/ }).click();
    await expect(page.locator('#watch-card')).toBeVisible();
    for (const width of [320, 375, 390, 430]) {
        await page.setViewportSize({ width, height: 844 });
        for (const dark of [false, true]) {
            await page.evaluate((dark) => document.documentElement.classList.toggle('dark', dark), dark);
            expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
            const escaped = await page.locator('#watch-form input').evaluateAll((inputs) =>
                inputs
                    .filter((input) => {
                        const parent = input.closest('.card')!.getBoundingClientRect();
                        const bounds = input.getBoundingClientRect();
                        return bounds.left < parent.left + 12 || bounds.right > parent.right - 12;
                    })
                    .map((input) => input.id)
            );
            expect(escaped).toEqual([]);
            await page.getByRole('button', { name: 'Настройки', exact: true }).click();
            expect(
                await page.locator('#theme').evaluate((e) => e.getBoundingClientRect().height)
            ).toBeGreaterThanOrEqual(44);
            expect(await page.locator('#settings').evaluate((e) => e.getBoundingClientRect().width)).toBe(width);
            await page.getByRole('button', { name: 'Закрыть настройки' }).click();
        }
    }
    await page.setViewportSize({ width: 390, height: 844 });
    await page.screenshot({ path: test.info().outputPath('planner-mobile.png'), fullPage: true });
    await page.getByRole('button', { name: 'Настройки', exact: true }).click();
    await page.screenshot({ path: test.info().outputPath('settings-mobile.png') });
});

test('new trip saves separate walking and preparation times and returns to dashboard', async ({ page }) => {
    await mockAPI(page);
    let saved: any = null;
    await page.route('**/api/observations', async (route) => {
        if (route.request().method() === 'POST')
            saved = {
                ...route.request().postDataJSON(),
                id: watchId,
                status: 'active',
                nextCheckAt: new Date(Date.now() + 3600000).toISOString(),
                candidates: [],
            };
        await route.fulfill({ json: route.request().method() === 'POST' ? saved : saved ? [saved] : [] });
    });
    await page.goto('/');
    await page.getByRole('button', { name: 'Добавить поездку', exact: true }).click();
    await page.getByRole('button', { name: /Алтуфьевское шоссе/ }).click();
    await page.getByRole('checkbox').check();
    await page.locator('#prepare').fill('2');
    await page.locator('#walk').fill('4');
    await page.getByRole('button', { name: 'Напомнить, когда выходить' }).click();
    await expect(page.getByRole('heading', { name: 'Мои поездки' })).toBeVisible();
    expect(saved.prepare).toBe(2);
    expect(saved.walk).toBe(4);
    await expect(page.locator('#observations .watch')).toHaveCount(1);
    await expect(page.locator('#suggestion-card')).toBeVisible();
});

test('push opens the retained bus after observation has been sent', async ({ page }) => {
    const calls = await mockAPI(page);
    const now = Date.now();
    const notified = {
        number: '571',
        destination: 'Отрадное',
        arrival: new Date(now + 600000).toISOString(),
        departure: new Date(now + 240000).toISOString(),
        prepareAt: new Date(now).toISOString(),
    };
    await page.route('**/api/observations', (route) =>
        route.fulfill({
            json: [
                {
                    id: watchId,
                    stopId: stop.id,
                    status: 'sent',
                    target: notified.departure,
                    prepare: 2,
                    walk: 3,
                    routes: ['r/d'],
                    notified,
                    stale: true,
                    candidates: [],
                },
            ],
        })
    );
    await page.goto(`/?observation=${watchId}`);
    await expect(page.locator('#next-trip')).toContainText('571');
    await expect(page.locator('#next-trip')).toContainText('Прогноз из отправленного уведомления');
    await expect(page.locator('#observations')).toContainText('Уведомление отправлено');
    expect(calls.filter((p) => p.startsWith('/api/board/'))).toHaveLength(0);
});
