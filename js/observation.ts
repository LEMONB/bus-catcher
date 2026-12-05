export function departureWindow(date: string, clock: string, before: number, after: number) {
    const target = new Date(`${date}T${clock}:00+03:00`);
    if (!Number.isFinite(target.getTime())) throw new Error('Проверьте время выхода');
    return {
        target: target.toISOString(),
        start: new Date(target.getTime() - before * 60_000).toISOString(),
        end: new Date(target.getTime() + after * 60_000).toISOString(),
    };
}
export function routeKey(route: { id: string; direction: string }) {
    return `${route.id}/${route.direction}`;
}
export function arrivalLabel(arrival: string, now = Date.now()) {
    const minutes = Math.ceil((Date.parse(arrival) - now) / 60_000);
    return minutes <= 0 ? 'Прогноз истёк' : `${minutes} мин`;
}
export function decodePolyline(encoded: string, precision = 6): [number, number][] {
    const points: [number, number][] = [];
    let index = 0;
    let lat = 0;
    let lon = 0;
    while (index < encoded.length) {
        const values: number[] = [];
        for (let axis = 0; axis < 2; axis++) {
            let result = 0;
            let shift = 0;
            let byte: number;
            do {
                if (index >= encoded.length || shift > 30) return [];
                byte = encoded.charCodeAt(index++) - 63;
                if (byte < 0 || byte > 63) return [];
                result |= (byte & 31) << shift;
                shift += 5;
            } while (byte >= 32);
            values.push(result & 1 ? ~(result >> 1) : result >> 1);
        }
        lat += values[0];
        lon += values[1];
        points.push([lat / 10 ** precision, lon / 10 ** precision]);
    }
    return points;
}
