#!/usr/bin/env python3
"""Build the release snapshot offline; never run on the VPS."""
import csv
import json
from pathlib import Path

root = Path(__file__).resolve().parents[1]
source = root / 'data/gtfs'
with (source / 'routes.txt').open() as f:
    routes = {r['route_id']: r['route_short_name'] for r in csv.DictReader(f) if r['route_type'] == '3'}
with (source / 'trips.txt').open() as f:
    trips = {r['trip_id']: routes[r['route_id']] for r in csv.DictReader(f) if r['route_id'] in routes}
numbers = {}
for path in sorted(source.glob('stop_times_*.txt')):
    with path.open() as f:
        for row in csv.DictReader(f):
            number = trips.get(row['trip_id'])
            if number:
                numbers.setdefault(row['stop_id'], set()).add(number)
with (source / 'stops.txt').open() as f:
    stops = [dict(id=int(r['stop_id'].split('-')[-1]), name=r['stop_name'], direction='',
                  lat=float(r['stop_lat']), lon=float(r['stop_lon']), numbers=sorted(numbers[r['stop_id']]))
             for r in csv.DictReader(f) if r['stop_id'] in numbers]
stops = [s for s in stops if s['id'] != 23158]
stops.append(dict(id=23158, name='Алтуфьевское шоссе, 38', direction='В центр, к Отрадному',
                  lat=55.87081, lon=37.584644, numbers=['571', '573', '637', '803']))
result = dict(source='GTFS из репозитория; дата исходного каталога неизвестна. Остановка 23158 проверена 05.12.2026.',
              updated='2026-12-05', stops=sorted(stops, key=lambda s: s['id']))
(root / 'data/catalogue.json').write_text(json.dumps(result, ensure_ascii=False, separators=(',', ':')) + '\n')
print(f'Prepared {len(stops)} stops; original GTFS files preserved.')
