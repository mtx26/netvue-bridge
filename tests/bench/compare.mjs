// Puts the scenario's runs of several versions side by side: reads the
// report.json of every directory of /out and writes /out/compare.html, the
// steps' results then each image under its name, one column per version.
import { readdirSync, readFileSync, existsSync, writeFileSync } from 'node:fs';

const OUT = '/out';
const numeric = (a, b) => a.localeCompare(b, 'en', { numeric: true });
const runs = readdirSync(OUT, { withFileTypes: true }).filter(d => d.isDirectory() && existsSync(`${OUT}/${d.name}/report.json`))
  .map(d => ({ dir: d.name, ...JSON.parse(readFileSync(`${OUT}/${d.name}/report.json`, 'utf8')) }))
  .sort((a, b) => numeric(a.dir, b.dir));
const escape = text => String(text).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
const names = [], pictures = [];
for (const run of runs) {
  for (const step of run.steps) {
    if (!names.includes(step.name)) names.push(step.name);
    for (const image of step.images) if (!pictures.includes(image) && !image.startsWith('failure-')) pictures.push(image);
  }
}
const head = `<tr><th></th>${runs.map(r => `<th>${escape(r.dir)}<br><small>bridge ${escape(r.version)}, revision ${r.revision}</small></th>`).join('')}</tr>`;
const results = names.map(name => `<tr><td>${escape(name)}</td>${runs.map(run => {
  const step = run.steps.find(s => s.name === name);
  return step ? `<td class="${step.result}" title="${escape(step.note)}">${step.result} <small>${step.seconds} s</small>` +
    `${step.result === 'FAIL' ? `<br><small>${escape(step.note)}</small>` : ''}</td>` : '<td class="absent">–</td>';
}).join('')}</tr>`).join('\n');
const gallery = pictures.map(image => `<tr><td>${escape(image)}</td>${runs.map(run =>
  existsSync(`${OUT}/${run.dir}/${image}`) ? `<td><a href="${run.dir}/${image}"><img loading="lazy" src="${run.dir}/${image}" alt="${escape(image)} in ${escape(run.dir)}"></a></td>`
    : '<td class="absent">–</td>').join('')}</tr>`).join('\n');
writeFileSync(`${OUT}/compare.html`, `<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Bench scenario: ${runs.map(r => escape(r.dir)).join(', ')}</title>
<style>
  body { font: 14px/1.4 system-ui, sans-serif; margin: 1.5rem; color: #1c1c1c; background: #fafafa; }
  table { border-collapse: collapse; margin-bottom: 2.5rem; }
  th, td { border: 1px solid #d0d0d0; padding: .35rem .6rem; vertical-align: top; text-align: left; }
  th { background: #efefef; position: sticky; top: 0; }
  td.ok { background: #e3f4e3; } td.FAIL { background: #fbdcdc; font-weight: 600; } td.absent, td.skipped { background: #f0f0f0; color: #666; }
  img { width: 380px; display: block; border: 1px solid #bbb; }
  small { font-weight: 400; color: #555; }
</style>
<h1>Bench scenario</h1>
<p>Synthetic runs against the simulated home: they prove nothing about real cameras. "absent": the feature is not in that version.</p>
<h2>Steps</h2>
<table>${head}
${results}</table>
<h2>Images</h2>
<table>${head}
${gallery}</table>
</html>
`);
console.log(`compare.html: ${runs.length} runs, ${names.length} steps, ${pictures.length} images`);
