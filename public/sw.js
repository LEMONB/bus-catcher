const CACHE = 'buscatcher-go-__BUILD_ID__';
self.addEventListener('install', (event) => {
    event.waitUntil(
        (async () => {
            const cache = await caches.open(CACHE);
            const response = await fetch('/', { cache: 'reload' });
            if (!response.ok) throw new Error('Shell unavailable');
            const html = await response.clone().text();
            const assets = [...html.matchAll(/(?:src|href)="(\/assets\/[^" ]+)"/g)].map((match) => match[1]);
            await cache.addAll([...new Set(assets), '/icon-192.png', '/manifest.webmanifest']);
            await cache.put('/index.html', response);
            // Activate only after older clients close; their hashed assets remain valid.
        })()
    );
});
self.addEventListener('activate', (event) => {
    event.waitUntil(
        (async () => {
            for (const key of await caches.keys())
                if (key !== CACHE && key.startsWith('buscatcher')) await caches.delete(key);
            await self.clients.claim();
        })()
    );
});
self.addEventListener('fetch', (event) => {
    const url = new URL(event.request.url);
    if (
        event.request.method !== 'GET' ||
        url.origin !== self.location.origin ||
        url.pathname.startsWith('/api/') ||
        url.pathname === '/health'
    )
        return;
    if (event.request.mode === 'navigate') {
        event.respondWith(
            (async () => {
                try {
                    const response = await fetch(event.request, {
                        signal: AbortSignal.timeout(3000),
                    });
                    if (response.ok) return response;
                } catch {
                    /* Offline shell contains no account data. */
                }
                return (await caches.match('/index.html')) || Response.error();
            })()
        );
    } else if (url.pathname.startsWith('/assets/')) {
        event.respondWith(
            (async () => {
                const cache = await caches.open(CACHE);
                const cached = await cache.match(event.request);
                if (cached) return cached;
                const response = await fetch(event.request);
                if (response.ok && !response.headers.get('content-type')?.includes('text/html'))
                    await cache.put(event.request, response.clone());
                return response;
            })()
        );
    }
});
self.addEventListener('push', (event) => {
    let payload;
    try {
        payload = event.data?.json();
    } catch {
        return;
    }
    if (!payload || !/^[a-f0-9]{64}$/.test(payload.observationId)) return;
    event.waitUntil(
        self.registration.showNotification(payload.title, {
            body: payload.body,
            tag: payload.tag,
            icon: '/icon-192.png',
            data: { id: payload.observationId },
        })
    );
});
self.addEventListener('notificationclick', (event) => {
    event.notification.close();
    const id = event.notification.data?.id;
    if (!/^[a-f0-9]{64}$/.test(id)) return;
    event.waitUntil(
        (async () => {
            const windows = await self.clients.matchAll({
                type: 'window',
                includeUncontrolled: true,
            });
            for (const client of windows)
                if (new URL(client.url).origin === self.location.origin) {
                    client.postMessage({ type: 'observation', id });
                    await client.focus();
                    return;
                }
            await self.clients.openWindow(`/?observation=${id}`);
        })()
    );
});
