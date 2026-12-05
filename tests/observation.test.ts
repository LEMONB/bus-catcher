import { describe, expect, it } from 'vitest';
import { arrivalLabel, decodePolyline, departureWindow, routeKey } from '../js/observation';
describe('one-off observation', () => {
    it('uses Moscow time independently of device timezone and handles midnight', () => {
        expect(departureWindow('2026-12-06', '00:05', 10, 10)).toEqual({
            target: '2026-12-05T21:05:00.000Z',
            start: '2026-12-05T20:55:00.000Z',
            end: '2026-12-05T21:15:00.000Z',
        });
    });
    it('keeps directions distinct and never presents expired predictions as current', () => {
        expect(routeKey({ id: '571', direction: 'out' })).not.toBe(routeKey({ id: '571', direction: 'in' }));
        expect(arrivalLabel('2026-12-05T06:00:00Z', Date.parse('2026-12-05T06:01:00Z'))).toBe('Прогноз истёк');
    });
    it('decodes route geometry and rejects truncation', () => {
        expect(decodePolyline('_p~iF~ps|U_ulLnnqC_mqNvxq`@', 5)).toEqual([
            [38.5, -120.2],
            [40.7, -120.95],
            [43.252, -126.453],
        ]);
        expect(decodePolyline('_p')).toEqual([]);
        expect(decodePolyline('}k_qiBivopfA')).toEqual([[55.869647, 37.511541]]);
    });
});
