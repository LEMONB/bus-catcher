import '../css/pwa.css';
import { arrivalLabel, decodePolyline, departureWindow, routeKey } from './observation';
import type * as Leaflet from 'leaflet';

type Stop = {
    id: number;
    name: string;
    direction: string;
    lat: number;
    lon: number;
    numbers: string[];
};
type Route = {
    id: string;
    direction: string;
    number: string;
    destination: string;
    polyline?: string;
    forecasts: { arrival: string; telemetry: boolean }[] | null;
};
type Board = {
    stopId: number;
    routes: Route[];
    fetchedAt: string;
    nextAllowed: string;
    stale: boolean;
};
type Candidate = { number: string; destination: string; arrival: string; departure: string; prepareAt: string };
type Watch = {
    id: string;
    stopId: number;
    status: string;
    message: string;
    nextCheckAt: string;
    target: string;
    routes: string[];
    numbers?: string[];
    prepare: number;
    walk?: number;
    margin: number;
    start: string;
    end: string;
    candidates?: Candidate[];
    notified?: Candidate;
    fetchedAt?: string;
    stale?: boolean;
};
const el = <T extends HTMLElement = HTMLElement>(id: string) => document.getElementById(id) as T;
const input = (id: string) => el<HTMLInputElement>(id);
let username = '';
let watches: Watch[] = [];
let stops: Stop[] = [];
let selected: Stop | undefined;
let board: Board | undefined;
let checked = new Set<string>();
let busy = false;
let watchTimer: ReturnType<typeof setTimeout> | undefined;
let leaflet: typeof Leaflet | undefined;
let map: Leaflet.Map | undefined;
let markers: Leaflet.LayerGroup | undefined;
let geometry: Leaflet.LayerGroup | undefined;
let selectionVersion = 0;
let pulling = 0;
let registration: ServiceWorkerRegistration | undefined;
const settings = el<HTMLDialogElement>('settings');

async function api<T>(path: string, method = 'GET', body?: unknown): Promise<T> {
    const response = await fetch(`/api/${path}`, {
        method,
        credentials: 'same-origin',
        cache: 'no-store',
        signal: AbortSignal.timeout(35_000),
        headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (!response.ok) {
        if (response.status === 401 && username) {
            clearAccount();
            showLogin();
        }
        throw new Error((await response.text()).trim() || 'Не удалось выполнить запрос');
    }
    return response.json();
}
function status(message: string) {
    el('status').textContent = message;
    el('settings-status').textContent = message;
}
async function action(work: () => Promise<void>) {
    if (busy) return;
    busy = true;
    const buttons = [...document.querySelectorAll<HTMLButtonElement>('button:not([disabled])')];
    buttons.forEach((b) => {
        b.disabled = true;
    });
    try {
        await work();
    } catch (e) {
        status(e instanceof Error ? e.message : 'Ошибка соединения');
    } finally {
        busy = false;
        buttons.forEach((b) => {
            b.disabled = false;
        });
        renderDashboard();
    }
}
function showLogin() {
    el('auth').hidden = false;
    el('app').hidden = true;
    el('account-settings').hidden = true;
}
function clearAccount() {
    clearTimeout(watchTimer);
    username = '';
    watches = [];
    el('next-trip').replaceChildren();
    el('alternatives').replaceChildren();
    selected = undefined;
    board = undefined;
    checked.clear();
    stops = [];
    selectionVersion++;
    markers?.clearLayers();
    geometry?.clearLayers();
    for (const id of ['routes', 'results', 'observations', 'stop-name']) el(id).replaceChildren();
    for (const id of ['board-card', 'watch-card', 'observation-card']) el(id).hidden = true;
    input('search').value = '';
    input('password').value = '';
}
function preferences() {
    try {
        return JSON.parse(localStorage.getItem(`buscatcher:${username}`) || '{}');
    } catch {
        return {};
    }
}
function savePreferences() {
    const values: Record<string, string> = {};
    for (const id of ['time', 'before', 'after', 'prepare', 'walk', 'margin']) values[id] = input(id).value;
    localStorage.setItem(
        `buscatcher:${username}`,
        JSON.stringify({ stopId: selected?.id, routes: [...checked], values })
    );
}
function applyTheme() {
    const theme = localStorage.getItem('buscatcher:theme') || 'system';
    el<HTMLSelectElement>('theme').value = theme;
    const dark = theme === 'dark' || (theme === 'system' && matchMedia('(prefers-color-scheme: dark)').matches);
    document.documentElement.classList.toggle('dark', dark);
    document.querySelector('meta[name=theme-color]')?.setAttribute('content', dark ? '#121418' : '#f3f4f6');
}
el('theme').addEventListener('change', () => {
    localStorage.setItem('buscatcher:theme', el<HTMLSelectElement>('theme').value);
    applyTheme();
});
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', applyTheme);
applyTheme();
el('settings-button').addEventListener('click', () => settings.showModal());
settings.addEventListener('click', (e) => {
    if (e.target === settings && e.offsetY < 0) settings.close();
});

async function login(register = false) {
    const me = await api<{ username: string }>(register ? 'register' : 'login', 'POST', {
        username: input('username').value,
        password: input('password').value,
    });
    input('password').value = '';
    await signedIn(me.username);
    status('');
}
el('auth-form').addEventListener('submit', (e) => {
    e.preventDefault();
    void action(() => login());
});
el('register').addEventListener('click', () => {
    if (el<HTMLFormElement>('auth-form').reportValidity()) void action(() => login(true));
});
el('logout').addEventListener(
    'click',
    () =>
        void action(async () => {
            // Remove this device before logout, so another account cannot receive its notifications.
            const sub = await registration?.pushManager?.getSubscription();
            if (sub) await api('push/subscriptions', 'DELETE', { endpoint: sub.endpoint });
            await api('logout', 'POST');
            clearAccount();
            showLogin();
            settings.close();
            status('Вы вышли из аккаунта');
        })
);
async function signedIn(name: string) {
    username = name;
    el('auth').hidden = true;
    el('app').hidden = false;
    el('account-settings').hidden = false;
    const catalogue = await api<{
        source: string;
        updated: string;
        stops: Stop[];
    }>('stops');
    stops = catalogue.stops;
    el('catalogue-note').textContent = `Каталог: ${catalogue.source}`;
    const prefs = preferences();
    if (prefs.values && prefs.values.walk === undefined && prefs.values.prepare) {
        const total = Number(prefs.values.prepare);
        prefs.values.walk = String(Math.min(3, total));
        prefs.values.prepare = String(Math.max(0, total - Number(prefs.values.walk)));
    }
    for (const id of ['time', 'before', 'after', 'prepare', 'walk', 'margin'])
        if (prefs.values?.[id]) input(id).value = prefs.values[id];
    const day = new Intl.DateTimeFormat('sv-SE', {
        timeZone: 'Europe/Moscow',
    }).format(new Date());
    input('date').value = day;
    if (Date.parse(`${day}T${input('time').value}:00+03:00`) <= Date.now() - Number(input('after').value) * 60_000) {
        input('date').value = new Intl.DateTimeFormat('sv-SE', {
            timeZone: 'Europe/Moscow',
        }).format(new Date(Date.now() + 86_400_000));
    }
    renderSearch();
    showDashboard();
    await loadWatches();
    await pushStatus();
}
function renderSearch() {
    const query = input('search').value.trim().toLocaleLowerCase('ru');
    const matches = (
        query
            ? stops.filter((s) => s.name.toLocaleLowerCase('ru').includes(query))
            : stops.filter((s) => s.id === 23158)
    ).slice(0, 15);
    const fragment = document.createDocumentFragment();
    for (const stop of matches) {
        const b = document.createElement('button');
        const small = document.createElement('small');
        b.textContent = stop.name;
        small.textContent = `${stop.direction || 'Направление уточняется в табло'} · ${stop.numbers.join(', ')}`;
        b.append(small);
        b.addEventListener('click', () => void action(() => chooseStop(stop)));
        fragment.append(b);
    }
    if (!matches.length) {
        const p = document.createElement('p');
        p.textContent = 'Остановка не найдена. Попробуйте другое название или карту.';
        fragment.append(p);
    }
    el('results').replaceChildren(fragment);
}
input('search').addEventListener('input', renderSearch);
async function chooseStop(stop: Stop, routes = new Set<string>()) {
    selected = stop;
    checked = routes;
    board = undefined;
    selectionVersion++;
    el('stop-name').textContent = stop.name;
    el('stop-direction').textContent = stop.direction;
    el('board-card').hidden = false;
    el('watch-card').hidden = true;
    el('routes').replaceChildren();
    el('freshness').textContent = 'Загружаем прогноз…';
    if (map) map.setView([stop.lat, stop.lon], 16);
    savePreferences();
    await refreshBoard(false);
    el('board-card').scrollIntoView({
        behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth',
        block: 'start',
    });
}
async function refreshBoard(manual = true) {
    if (!selected) return;
    if (manual && board && Date.now() < Date.parse(board.nextAllowed)) {
        status('Прогноз уже обновляли недавно. Следующее обновление — не чаще раза в минуту.');
        return;
    }
    const version = selectionVersion;
    const result = await api<Board>(`board/${selected.id}${manual ? '/refresh' : ''}`, manual ? 'POST' : 'GET');
    if (version !== selectionVersion) return;
    board = result;
    const available = new Set(board.routes.map(routeKey));
    checked = new Set([...checked].filter((r) => available.has(r)));
    renderRoutes();
    renderFreshness();
    renderGeometry();
    savePreferences();
    el('watch-card').hidden = false;
    status(board.stale ? 'Источник недоступен. Показываем последний сохранённый прогноз.' : '');
}
el('refresh').addEventListener('click', () => void action(() => refreshBoard()));
function renderFreshness() {
    if (!board) return;
    const age = Math.max(0, Math.floor((Date.now() - Date.parse(board.fetchedAt)) / 60_000));
    el('freshness').textContent =
        `${board.stale ? 'Устаревшие данные. ' : ''}Получено ${age ? `${age} мин назад` : 'менее минуты назад'}. Отсчёт расчётный; автоматического обновления табло нет.`;
    document.querySelectorAll<HTMLElement>('[data-arrival]').forEach((n) => {
        n.textContent = arrivalLabel(n.dataset.arrival!);
    });
}
function renderRoutes() {
    const fragment = document.createDocumentFragment();
    for (const route of board?.routes || []) {
        const label = document.createElement('label');
        label.className = 'route';
        const checkbox = document.createElement('input');
        checkbox.type = 'checkbox';
        checkbox.checked = checked.has(routeKey(route));
        checkbox.addEventListener('change', () => {
            if (checkbox.checked) checked.add(routeKey(route));
            else checked.delete(routeKey(route));
            savePreferences();
            renderGeometry();
        });
        const info = document.createElement('div');
        const title = document.createElement('strong');
        title.textContent = `${route.number} → ${route.destination}`;
        info.append(title);
        const times = document.createElement('p');
        for (const f of route.forecasts || []) {
            const eta = document.createElement('span');
            eta.dataset.arrival = f.arrival;
            eta.textContent = arrivalLabel(f.arrival);
            times.append(eta, document.createTextNode(f.telemetry ? ' · телеметрия  ' : ' · расписание  '));
        }
        if (!route.forecasts?.length) times.textContent = 'Прогноза пока нет';
        info.append(times);
        label.append(checkbox, info);
        fragment.append(label);
    }
    if (!board?.routes.length) {
        const p = document.createElement('p');
        p.textContent = 'Нет доступных маршрутов для этой остановки.';
        fragment.append(p);
    }
    el('routes').replaceChildren(fragment);
}
// Only text changes; never contacts our API or the transport provider.
setInterval(() => {
    if (!document.hidden) {
        renderFreshness();
        renderDashboard();
    }
}, 30_000);
document.addEventListener('visibilitychange', () => {
    if (!document.hidden) {
        renderFreshness();
        renderDashboard();
        if (username) void loadWatches().catch(() => {});
    }
});

el('map-toggle').addEventListener(
    'click',
    () =>
        void action(async () => {
            const container = el('map');
            container.hidden = !container.hidden;
            el('map-toggle').setAttribute('aria-expanded', String(!container.hidden));
            if (container.hidden) return;
            if (!map) {
                leaflet = await import('leaflet');
                await import('leaflet/dist/leaflet.css');
                map = leaflet
                    .map(container, { preferCanvas: true })
                    .setView(selected ? [selected.lat, selected.lon] : [55.87081, 37.584644], 15);
                leaflet
                    .tileLayer('https://tile.openstreetmap.org/{z}/{x}/{y}.png', {
                        attribution: '© <a href="https://www.openstreetmap.org/copyright">OpenStreetMap</a>',
                        maxZoom: 19,
                    })
                    .addTo(map);
                markers = leaflet.layerGroup().addTo(map);
                geometry = leaflet.layerGroup().addTo(map);
                map.on('moveend', renderMarkers);
            }
            map.invalidateSize();
            renderMarkers();
            renderGeometry();
        })
);
function renderMarkers() {
    if (!map || !leaflet || !markers) return;
    markers.clearLayers();
    const bounds = map.getBounds();
    for (const stop of stops.filter((s) => bounds.contains([s.lat, s.lon])).slice(0, 300)) {
        const button = document.createElement('button');
        button.textContent = `${stop.name} · ${stop.direction || stop.numbers.join(', ')}`;
        button.addEventListener('click', () => void action(() => chooseStop(stop)));
        leaflet
            .circleMarker([stop.lat, stop.lon], {
                radius: 7,
                color: '#047857',
                fillOpacity: 0.8,
            })
            .bindPopup(button)
            .addTo(markers);
    }
}
function renderGeometry() {
    geometry?.clearLayers();
    if (!leaflet || !geometry) return;
    for (const r of board?.routes || [])
        if (checked.has(routeKey(r)) && r.polyline)
            leaflet.polyline(decodePolyline(r.polyline), { color: '#047857', weight: 4 }).addTo(geometry);
}

el('watch-form').addEventListener('submit', (e) => {
    e.preventDefault();
    void action(async () => {
        if (!selected || !checked.size) throw new Error('Выберите остановку и хотя бы один маршрут');
        const window = departureWindow(
            input('date').value,
            input('time').value,
            Number(input('before').value),
            Number(input('after').value)
        );
        await api('observations', 'POST', {
            stopId: selected.id,
            routes: [...checked],
            ...window,
            prepare: Number(input('prepare').value),
            walk: Number(input('walk').value),
            margin: Number(input('margin').value),
        });
        savePreferences();
        await loadWatches();
        showDashboard();
        status('Отслеживание включено. Приложение можно закрыть.');
    });
});
el('watch-refresh').addEventListener('click', () => void action(loadWatches));
function showDashboard() {
    el('dashboard').hidden = false;
    el('planner').hidden = true;
    if (location.hash === '#plan') history.replaceState(null, '', location.pathname + location.search);
    renderDashboard();
}
async function openPlanner(repeat = false) {
    el('dashboard').hidden = true;
    el('planner').hidden = false;
    history.pushState({ planner: true }, '', '#plan');
    if (repeat) {
        const prefs = preferences();
        const stop = stops.find((s) => s.id === prefs.stopId);
        if (stop) await chooseStop(stop, new Set(prefs.routes || []));
    }
    window.scrollTo({ top: 0 });
    input('search').focus({ preventScroll: true });
}
el('new-trip').addEventListener('click', () => void action(() => openPlanner()));
el('repeat-trip').addEventListener('click', () => void action(() => openPlanner(true)));
el('back-dashboard').addEventListener('click', () => {
    showDashboard();
    window.scrollTo({ top: 0 });
});
window.addEventListener('popstate', () => {
    el('dashboard').hidden = location.hash === '#plan';
    el('planner').hidden = location.hash !== '#plan';
});
function textNode(tag: string, text: string, className = '') {
    const node = document.createElement(tag);
    node.textContent = text;
    node.className = className;
    return node;
}
function clock(value: string) {
    return new Date(value).toLocaleTimeString('ru', { timeZone: 'Europe/Moscow', hour: '2-digit', minute: '2-digit' });
}
function tripDate(value: string) {
    return new Date(value).toLocaleString('ru', {
        timeZone: 'Europe/Moscow',
        day: 'numeric',
        month: 'short',
        hour: '2-digit',
        minute: '2-digit',
    });
}
function usableCandidates(watch: Watch) {
    if (watch.status === 'sent')
        return watch.notified && Date.parse(watch.notified.arrival) > Date.now() ? [watch.notified] : [];
    if (watch.stale || !watch.fetchedAt || Date.now() - Date.parse(watch.fetchedAt) > 60_000) return [];
    return (watch.candidates || []).filter(
        (c) => Date.parse(c.arrival) >= Date.now() + (watch.prepare + (watch.walk || 0)) * 60_000
    );
}
function renderDashboard() {
    if (!username) return;
    const active = watches
        .filter(
            (w) =>
                w.status === 'active' ||
                (w.status === 'sent' && w.notified && Date.parse(w.notified.arrival) > Date.now())
        )
        .sort((a, b) => Date.parse(a.target) - Date.parse(b.target));
    const watch = active[0];
    const hero = el('next-trip');
    const alternatives = el('alternatives');
    hero.replaceChildren();
    alternatives.replaceChildren();
    el('alternatives-card').hidden = true;
    if (!watch) {
        hero.append(
            textNode('h2', 'Пока нет предстоящих поездок'),
            textNode('p', 'Выберите остановку, маршруты и время выхода. Напомним, когда пора собираться.', 'muted')
        );
    } else {
        const stopName = stops.find((s) => s.id === watch.stopId)?.name || 'Остановка';
        hero.append(
            textNode('p', 'БЛИЖАЙШАЯ ПОЕЗДКА', 'eyebrow'),
            textNode('h2', stopName),
            textNode('p', `${tripDate(watch.target)} · Москва`, 'muted')
        );
        const choices = usableCandidates(watch);
        const best = choices[0];
        if (best) {
            hero.append(
                textNode('p', `Автобус ${best.number}`, 'bus-number'),
                textNode('p', best.destination, 'muted')
            );
            const departure = watch.walk === undefined ? best.prepareAt : best.departure;
            hero.append(
                textNode('p', watch.walk === undefined ? 'Начать собираться' : 'Выходить', 'small'),
                textNode('p', clock(departure), 'departure-time')
            );
            hero.append(
                textNode(
                    'p',
                    `Сборы с ${clock(best.prepareAt)} · автобус в ${clock(best.arrival)} (${arrivalLabel(best.arrival)})`,
                    'small'
                )
            );
            hero.append(
                textNode(
                    'p',
                    watch.status === 'sent'
                        ? 'Прогноз из отправленного уведомления · больше не обновляется'
                        : 'По телеметрии · отсчёт по сохранённому прогнозу',
                    'small muted'
                )
            );
            for (const c of choices.slice(1, 4)) {
                const row = textNode('div', '', 'alternative');
                const time = watch.walk === undefined ? c.prepareAt : c.departure;
                const delta = Math.round((Date.parse(time) - Date.parse(watch.target)) / 60000);
                row.append(
                    textNode('strong', `${c.number} · ${clock(time)}`),
                    textNode('p', `${c.destination} · автобус в ${clock(c.arrival)}`, 'small muted'),
                    textNode(
                        'p',
                        delta
                            ? `${Math.abs(delta)} мин ${delta > 0 ? 'позже' : 'раньше'} желаемого`
                            : 'В желаемое время',
                        'small'
                    )
                );
                alternatives.append(row);
            }
            el('alternatives-card').hidden = alternatives.childElementCount === 0;
        } else {
            const future = Date.parse(watch.start) - watch.prepare * 60000 > Date.now();
            const old =
                watch.fetchedAt &&
                !watch.fetchedAt.startsWith('0001') &&
                Date.now() - Date.parse(watch.fetchedAt) > 60000;
            hero.append(
                textNode(
                    'p',
                    future ? 'Прогноз появится ближе к поездке' : old ? 'Прогноз устарел' : 'Ждём подходящий автобус',
                    'empty-title'
                )
            );
            hero.append(
                textNode(
                    'p',
                    future
                        ? 'Отслеживание включено. Заранее запрашивать транспортный источник не будем.'
                        : 'Свежее время выхода пока неизвестно. Отслеживание продолжает работать.',
                    'muted small'
                )
            );
        }
        if (watch.fetchedAt && !watch.fetchedAt.startsWith('0001'))
            hero.append(textNode('p', `Данные на ${clock(watch.fetchedAt)}`, 'small muted'));
        const refresh = textNode('button', 'Обновить прогноз поездки') as HTMLButtonElement;
        refresh.disabled = busy;
        refresh.addEventListener(
            'click',
            () =>
                void action(async () => {
                    await api(`board/${watch.stopId}/refresh`, 'POST');
                    await loadWatches();
                })
        );
        if (watch.status === 'active') hero.append(refresh);
    }
    const prefs = preferences();
    const lastStop = stops.find((s) => s.id === prefs.stopId);
    el('suggestion-card').hidden = !lastStop;
    if (lastStop) el('suggestion-text').textContent = `${lastStop.name} · последние выбранные маршруты`;
}
async function loadWatches() {
    clearTimeout(watchTimer);
    watches = await api<Watch[]>('observations');
    const fragment = document.createDocumentFragment();
    const names: Record<string, string> = {
        active: 'Включено',
        sent: 'Уведомление отправлено',
        failed: 'Ошибка отправки',
        sending: 'Отправляем уведомление',
        expired: 'Завершено',
        cancelled: 'Отменено',
    };
    watches.sort(
        (a, b) =>
            Number(b.status === 'active') - Number(a.status === 'active') || Date.parse(a.target) - Date.parse(b.target)
    );
    for (const watch of watches) {
        const row = textNode('div', '', 'watch');
        row.id = `watch-${watch.id}`;
        row.append(
            textNode('p', tripDate(watch.target), 'trip-date'),
            textNode('strong', stops.find((s) => s.id === watch.stopId)?.name || 'Остановка')
        );
        if (watch.numbers?.length) row.append(textNode('p', `Маршруты: ${watch.numbers.join(', ')}`, 'small'));
        row.append(textNode('p', names[watch.status] || watch.status, 'small watch-status'));
        if (watch.message) row.append(textNode('p', watch.message, 'small muted'));
        if (watch.walk === undefined)
            row.append(textNode('p', 'Время старой поездки включает сборы и дорогу.', 'small muted'));
        if (watch.status === 'active') {
            const cancel = textNode('button', 'Отменить отслеживание');
            cancel.addEventListener(
                'click',
                () =>
                    void action(async () => {
                        await api(`observations/${watch.id}`, 'DELETE');
                        await loadWatches();
                    })
            );
            row.append(cancel);
        }
        fragment.append(row);
    }
    el('observations').replaceChildren(fragment);
    el('observation-card').hidden = !watches.length;
    renderDashboard();
    const next = Math.min(...watches.filter((w) => w.status === 'active').map((w) => Date.parse(w.nextCheckAt)));
    if (Number.isFinite(next) && !document.hidden)
        watchTimer = setTimeout(
            () => {
                void loadWatches().catch(() => {});
            },
            Math.min(2147483647, Math.max(60_000, next - Date.now() + 2000))
        );
    const focus = new URLSearchParams(location.search).get('observation');
    if (focus) {
        showDashboard();
        document.getElementById(`watch-${focus}`)?.scrollIntoView({ block: 'center' });
        history.replaceState(null, '', '/');
    }
}
async function pushStatus() {
    if (!registration || !('PushManager' in window)) {
        el('push-state').textContent = 'Push недоступен. На iPhone откройте приложение с экрана «Домой».';
        return;
    }
    const sub = await registration.pushManager.getSubscription();
    if (!sub) {
        el('push-state').textContent = 'Уведомления не подключены';
        return;
    }
    const saved = await api<{ connected: boolean; publicKey: string }>('push/status', 'POST', {
        endpoint: sub.endpoint,
    });
    const currentKey = sub.options.applicationServerKey;
    const encoded = currentKey
        ? btoa(String.fromCharCode(...new Uint8Array(currentKey)))
              .replace(/\+/g, '-')
              .replace(/\//g, '_')
              .replace(/=+$/, '')
        : '';
    el('push-state').textContent =
        saved.connected && saved.publicKey === encoded
            ? 'Уведомления подключены на этом устройстве'
            : 'Нужно переподключить уведомления';
}
el('push-connect').addEventListener('click', () => {
    // Request permission in the user gesture, before network awaits (iOS).
    if (!('Notification' in window) || !registration || !('PushManager' in window)) {
        status('Откройте установленную PWA на устройстве с поддержкой push');
        return;
    }
    const permission = Notification.requestPermission();
    void action(async () => {
        if ((await permission) !== 'granted') throw new Error('Разрешите уведомления в настройках устройства');
        const { publicKey } = await api<{ publicKey: string }>('push/key');
        const key = Uint8Array.from(atob(publicKey.replace(/-/g, '+').replace(/_/g, '/')), (c) => c.charCodeAt(0));
        let sub = await registration!.pushManager.getSubscription();
        const current = sub?.options.applicationServerKey;
        if (
            sub &&
            (!current || new Uint8Array(current).some((b, i) => b !== key[i]) || current.byteLength !== key.length)
        ) {
            await api('push/subscriptions', 'DELETE', { endpoint: sub.endpoint });
            if (!(await sub.unsubscribe())) throw new Error('Не удалось отключить старую подписку');
            sub = null;
        }
        sub ??= await registration!.pushManager.subscribe({
            userVisibleOnly: true,
            applicationServerKey: key,
        });
        await api('push/subscriptions', 'POST', sub.toJSON());
        await pushStatus();
        status('Уведомления подключены');
    });
});
el('push-disconnect').addEventListener(
    'click',
    () =>
        void action(async () => {
            const sub = await registration?.pushManager?.getSubscription();
            if (sub) {
                await api('push/subscriptions', 'DELETE', { endpoint: sub.endpoint });
                if (!(await sub.unsubscribe())) throw new Error('Повторите отключение подписки');
            }
            await pushStatus();
            status('Уведомления на этом устройстве отключены');
        })
);
// Pull-to-refresh only starts outside controls and the map, at the top of the page.
document.addEventListener(
    'touchstart',
    (e) => {
        const target = e.target as HTMLElement;
        pulling =
            !busy &&
            selected &&
            scrollY <= 0 &&
            !settings.open &&
            !target.closest('input,select,button,label,#map,dialog')
                ? e.touches[0].clientY
                : 0;
    },
    { passive: true }
);
document.addEventListener(
    'touchend',
    (e) => {
        if (pulling && e.changedTouches[0].clientY - pulling > 90) void action(() => refreshBoard());
        pulling = 0;
    },
    { passive: true }
);
navigator.serviceWorker?.addEventListener('message', (e) => {
    if (e.data?.type === 'observation' && /^[a-f0-9]{64}$/.test(e.data.id)) {
        history.replaceState(null, '', `/?observation=${e.data.id}`);
        if (username) void action(loadWatches);
    }
});
async function boot() {
    if ('serviceWorker' in navigator && import.meta.env.PROD) {
        try {
            registration = await navigator.serviceWorker.register('/sw.js');
            await navigator.serviceWorker.ready;
        } catch {
            status('Не удалось подключить офлайн-режим и push. Проверьте соединение.');
        }
    }
    try {
        const me = await api<{ username: string }>('me');
        await signedIn(me.username);
    } catch (e) {
        if (!username) showLogin();
        else status(e instanceof Error ? e.message : 'Не удалось загрузить приложение');
    }
}
void boot();
