import { createHash } from 'node:crypto';
import { readFile, readdir, writeFile } from 'node:fs/promises';
const assets = (await readdir('dist/assets')).sort();
const hash = createHash('sha256');
hash.update(await readFile('dist/index.html'));
for (const name of assets) hash.update(await readFile(`dist/assets/${name}`));
const worker = await readFile('dist/sw.js', 'utf8');
hash.update(worker);
await writeFile('dist/sw.js', worker.replace('__BUILD_ID__', hash.digest('hex').slice(0, 16)));
