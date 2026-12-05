import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import { describe, expect, it, vi } from 'vitest';
const source = readFileSync('public/sw.js', 'utf8');
function worker(windows: any[] = []) {
    const handlers = new Map<string, (event: any) => void>();
    const showNotification = vi.fn(async () => {});
    const openWindow = vi.fn(async () => {});
    const fetch = vi.fn(() => {
        throw new Error('Push handling must not fetch forecasts');
    });
    runInNewContext(source, {
        URL,
        fetch,
        self: {
            location: { origin: 'https://bus.test' },
            addEventListener: (name: string, handler: (event: any) => void) => handlers.set(name, handler),
            registration: { showNotification },
            clients: { matchAll: async () => windows, openWindow },
        },
    });
    return { handlers, showNotification, openWindow, fetch };
}
describe('PWA notification handlers', () => {
    const id = 'a'.repeat(64);
    it('shows the intended observation and focuses its existing window without API calls', async () => {
        const window = { url: 'https://bus.test/', postMessage: vi.fn(), focus: vi.fn(async () => {}) };
        const w = worker([window]);
        let pending: Promise<void> = Promise.resolve();
        const waitUntil = (p: Promise<void>) => {
            pending = p;
        };
        w.handlers.get('push')!({
            data: { json: () => ({ observationId: id, title: 'Пора выходить', body: '571', tag: id }) },
            waitUntil,
        });
        await pending;
        expect(w.showNotification).toHaveBeenCalledWith(
            'Пора выходить',
            expect.objectContaining({ data: { id }, tag: id })
        );
        const close = vi.fn();
        w.handlers.get('notificationclick')!({ notification: { data: { id }, close }, waitUntil });
        await pending;
        expect(window.postMessage).toHaveBeenCalledWith({ type: 'observation', id });
        expect(window.focus).toHaveBeenCalledOnce();
        expect(w.openWindow).not.toHaveBeenCalled();
        expect(w.fetch).not.toHaveBeenCalled();
    });
    it('opens the observation when the PWA is closed and rejects arbitrary URLs', async () => {
        const w = worker();
        let pending: Promise<void> = Promise.resolve();
        w.handlers.get('notificationclick')!({
            notification: { data: { id }, close: () => {} },
            waitUntil: (p: Promise<void>) => {
                pending = p;
            },
        });
        await pending;
        expect(w.openWindow).toHaveBeenCalledWith(`/?observation=${id}`);
        w.handlers.get('push')!({
            data: { json: () => ({ observationId: 'https://evil.test' }) },
            waitUntil: () => {},
        });
        expect(w.showNotification).not.toHaveBeenCalled();
    });
});
