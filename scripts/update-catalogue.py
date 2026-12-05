#!/usr/bin/env python3
"""Fetch dataset 752 for a reviewed release, with mandatory platform TLS verification.
Run outside production. SSL_CERT_FILE may point to a separately verified CA bundle.
"""
import datetime
import json
import ssl
import urllib.request
from pathlib import Path

base = 'https://data.mos.ru/api/v2/odata/'
context = ssl.create_default_context()
def request(path, body=None):
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=data, headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, context=context, timeout=30) as response:
        return json.load(response)

meta = request('datasets/752')
epoch = datetime.datetime.strptime(meta['release']['createDate'], '%d.%m.%Y %H:%M:%S').strftime('%Y-%m-%d %H:%M:%S')
stops = []
for offset in range(0, 100000, 500):
    page = request('catalog/get', dict(id=meta['version']['publicationCatalogId'], epoch=epoch,
                                     timestamp=1, limit=500, offset=offset, fetchGeodata=True))
    if page.get('status') != 0:
        raise RuntimeError('Catalogue returned an error; previous snapshot retained')
    rows = page['response']
    for r in rows:
        if r.get('is_deleted') or r.get('EntryState') != 'активна':
            continue
        coords = r['geoData']['coordinates']
        numbers = [n.strip()[1:] for n in r['RouteNumbers'].split(';') if n.strip().startswith('А')]
        if numbers:
            stops.append(dict(id=int(r['ID']), name=r['StationName'], direction=r.get('Direction', ''),
                              lon=float(coords[0]), lat=float(coords[1]), numbers=numbers))
    if len(rows) < 500:
        break
if len(stops) < 5000 or len({s['id'] for s in stops}) != len(stops):
    raise RuntimeError('Incomplete/duplicate catalogue; previous snapshot retained')
result = dict(source='Открытые данные Москвы, набор 752: https://data.mos.ru/opendata/752',
              updated=epoch[:10], stops=sorted(stops, key=lambda s: s['id']))
path = Path(__file__).resolve().parents[1] / 'data/catalogue.json'
temp = path.with_suffix('.json.tmp')
temp.write_text(json.dumps(result, ensure_ascii=False, separators=(',', ':')) + '\n')
temp.replace(path)
print(f'Prepared {len(stops)} stops; review the diff before release.')
