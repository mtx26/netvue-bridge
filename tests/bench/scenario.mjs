// Bench scenario (#182), run by `scripts/bench.sh scenario` on a bench just
// started with BENCH_HA=1. It plays every case in the bridge's web page, then
// in Home Assistant, then some at the same time in both, against the
// simulated home and its faults. It writes in /out screenshots and camera
// images under fixed names, so that two versions can be compared, and
// report.md and report.json. Every step runs even after a failure; a step of
// a feature the bridge's version does not have is "absent". With QUICK=1, the
// run CI makes, the slowest steps are "skipped" and the pauses before a
// screenshot are shorter; with SHOTS=0, also CI's, only a failed step leaves
// a screenshot. With ONLY, a list of zones (ZONES below), only their steps and
// the ones they build on are played. The exit code is 1 when a step failed.
import { createRequire } from 'node:module';
import { writeFileSync } from 'node:fs';
import { AsyncLocalStorage } from 'node:async_hooks';

const { chromium } = createRequire('/node/')('playwright');
const { TOKEN, SUBNET = '172.31.251' } = process.env;
const BRIDGE = `http://${SUBNET}.10:8765`, CONTROL = `http://${SUBNET}.2:5556`, HA = `http://${SUBNET}.30:8123`;
const QUICK = process.env.QUICK === '1', SHOTS = process.env.SHOTS !== '0';
// The zones of the scenario, each with the zones its steps build on. ONLY, a list
// of zones separated by commas, plays those and what they build on; the other
// steps are "skipped".
const ZONES = {
  base: [], // the administrator, the Netvue account, the cameras; the final check
  'web-login': ['base'], // log in and out, the password, the API token
  'web-cameras': ['base'], // the list, its dialogs, adding, setting up, renaming, removing
  'web-settings': ['base'], // the settings panel, schedules, Wi-Fi, firmware, SD card
  'web-faults': ['base'], // lost sessions, reboot, power and network cuts, the relay, cloud outages
  'web-accounts': ['base'], // sharing, a second account, sign-up
  'ha-base': ['base'], // Home Assistant's first start, the bridge entry, its entities, the dashboard
  'ha-entities': ['base', 'ha-base'], // entities that change the camera or follow it
  'ha-flows': ['base', 'ha-base'], // forms: an account, a new camera; cameras removed on each side
  both: ['base', 'ha-base'], // the web page and Home Assistant at the same time
};
const ONLY = (process.env.ONLY || '').split(',').map(zone => zone.trim()).filter(Boolean);
const unknown = ONLY.filter(zone => !(zone in ZONES));
if (unknown.length) {
  console.error(`ONLY: unknown zone ${unknown.join(', ')}; the zones are ${Object.keys(ZONES).join(', ')}`);
  process.exit(2);
}
const PLAYED = new Set(ONLY.length ? ONLY.flatMap(zone => [zone, ...ZONES[zone]]) : Object.keys(ZONES));
const OUT = '/out';
const GARDEN = `${SUBNET}.21`, ENTRY = `${SUBNET}.22`, GARAGE = `${SUBNET}.23`, CHALET = 'relay-SN-CHALET';
const WORKSHOP = `${SUBNET}.24`, SHED = `${SUBNET}.25`;
const ADMIN = 'bench-admin-1', ADMIN_CHANGED = 'bench-admin-2';
const REBOOT = Number(process.env.REBOOT_SECONDS || 24) * 1000; // how long the bench's cameras reboot

const steps = [];
const current = new AsyncLocalStorage(); // the step that runs, also among several at once
const note = image => current.getStore()?.images.push(image);
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
const log = text => console.log(`${new Date().toISOString().slice(11, 19)} ${text}`);
class Absent extends Error {}
class Skipped extends Error {}

async function http(base, method, path, body, headers = {}) {
  const raw = typeof body === 'string' || body instanceof URLSearchParams;
  const response = await fetch(base + path, {
    method, signal: AbortSignal.timeout(200000),
    headers: { ...(body === undefined || raw ? {} : { 'Content-Type': 'application/json' }), ...headers },
    body: body === undefined ? undefined : raw ? body : JSON.stringify(body),
  });
  const text = await response.text();
  let json = null;
  try { json = JSON.parse(text); } catch { /* not JSON */ }
  return { status: response.status, json, text };
}
const api = (method, path, body) => http(BRIDGE, method, '/api/v1' + path, body, { Authorization: `Bearer ${TOKEN}` });
const control = (path, body = '') => http(CONTROL, 'POST', path, body);

function expect(condition, message) {
  if (!condition) throw new Error(message);
}
async function ok(promise, want = [200, 201, 202, 204]) {
  const reply = await promise;
  expect(want.includes(reply.status), `HTTP ${reply.status}: ${reply.text.slice(0, 200)}`);
  return reply.json;
}
// until polls probe until it returns something truthy.
async function until(what, probe, seconds = 60) {
  const deadline = Date.now() + seconds * 1000;
  for (;;) {
    let last;
    try { last = await probe(); } catch { last = undefined; }
    if (last) return last;
    if (Date.now() > deadline) throw new Error(`timed out after ${seconds} s waiting for ${what}`);
    await sleep(1000);
  }
}

// ---- The bridge, whatever its version
const bridge = await until('the bridge', async () => (await api('GET', '/status')).json, 60);
const [major, minor] = bridge.version.split('.').map(Number);
// A checkout's image has no version number: it has everything.
const has = (wantMajor, wantMinor) => !(major < wantMajor || (major === wantMajor && minor < wantMinor));
const since = (wantMajor, wantMinor, feature) => {
  if (!has(wantMajor, wantMinor)) throw new Absent(`${feature}: since ${wantMajor}.${wantMinor}`);
};
const camera = async host => {
  const reply = await api('GET', `/cameras/${host}`);
  return reply.status === 200 ? reply.json : null;
};
// Before 1.14 a running camera is "supervising" and its health tells the rest.
const stateOf = c => !c ? 'absent'
  : c.state !== 'supervising' ? c.state
    : c.cloud?.asleep ? 'asleep'
      : c.health?.last_frame_at && Date.now() - Date.parse(c.health.last_frame_at) < 8000 ? 'live' : 'unavailable';
const state = (host, want, seconds = 100) => until(`${host} ${want}`, async () => stateOf(await camera(host)) === want, seconds);
const simulated = async name => (await http(CONTROL, 'GET', '/status')).json.cameras.find(c => c.name === name);
const setting = (host, key, value) => ok(api('PUT', `/cameras/${host}/cloud/settings/${key}`, { value }));
const valueOf = async (host, key) => (await camera(host)).cloud.settings[key].value;
const applied = (host, key, value, seconds = 40) => until(`${key} = ${JSON.stringify(value)} on ${host}`,
  async () => JSON.stringify(await valueOf(host, key)) === JSON.stringify(value), seconds);

let page, haPage; // the bridge's web page, Home Assistant
async function shot(name, target = page) {
  if (!SHOTS && !name.startsWith('failure-')) return;
  await target.waitForTimeout(700);
  await target.screenshot({ path: `${OUT}/${name}.png` });
  note(`${name}.png`);
}
async function still(host, name) {
  // The first image after a change can be the one FFmpeg had in hand.
  await api('GET', `/cameras/${host}/still.jpg`);
  const response = await fetch(`${BRIDGE}/api/v1/cameras/${host}/still.jpg`, { headers: { Authorization: `Bearer ${TOKEN}` } });
  expect(response.status === 200, `still.jpg: HTTP ${response.status}`);
  const image = Buffer.from(await response.arrayBuffer());
  // A broken scaler stripes the image (#190): its rows then differ from
  // their neighbours, by 7 to 33 on average against under 2 when sound.
  const rows = await page.evaluate(async base64 => {
    const bitmap = await createImageBitmap(new Blob([Uint8Array.from(atob(base64), c => c.charCodeAt(0))], { type: 'image/jpeg' }));
    const canvas = new OffscreenCanvas(bitmap.width, bitmap.height);
    const context = canvas.getContext('2d');
    context.drawImage(bitmap, 0, 0);
    const { data, width, height } = context.getImageData(0, 0, bitmap.width, bitmap.height);
    let sum = 0;
    for (let i = 0; i < data.length - width * 4; i++) sum += Math.abs(data[i] - data[i + width * 4]);
    return sum / (width * (height - 1) * 4);
  }, image.toString('base64'));
  expect(rows < 5, `still.jpg of ${host} is striped: rows differ by ${rows.toFixed(1)} on average`);
  if (!SHOTS) return;
  writeFileSync(`${OUT}/${name}.jpg`, image);
  note(`${name}.jpg`);
}

// One page serves several steps at once: what uses it takes its turn.
let turn = Promise.resolve();
const locked = run => {
  const mine = turn.then(run, run);
  turn = mine.catch(() => {});
  return mine;
};
// step plays one case of a zone; slow marks the ones a quick run leaves out.
async function step(zone, name, run, slow = false) {
  if (!(zone in ZONES)) throw new Error(`step "${name}": unknown zone ${zone}`);
  const started = Date.now();
  const entry = { name, result: 'ok', note: '', images: [] };
  steps.push(entry);
  log(`> ${name}`);
  await current.run(entry, async () => {
    try {
      if (!PLAYED.has(zone)) throw new Skipped(`zone ${zone} not asked for (ONLY)`);
      if (slow && QUICK) throw new Skipped('left out of a quick run');
      entry.note = (await run()) || '';
    } catch (error) {
      entry.result = error instanceof Absent ? 'absent' : error instanceof Skipped ? 'skipped' : 'FAIL';
      entry.note = String(error.message || error).split('\n')[0];
      if (entry.result === 'FAIL') {
        const slug = 'failure-' + name.toLowerCase().replace(/[^a-z0-9]+/g, '-').slice(0, 60);
        await locked(async () => {
          try { if (page && !name.startsWith('HA')) await shot(slug + '-web'); } catch { /* no page */ }
          try { if (haPage && !name.startsWith('Web')) await shot(slug + '-ha', haPage); } catch { /* no page */ }
          await closeDialogs().catch(() => {});
        });
      }
      log(`  ${entry.result} ${name}: ${entry.note}`);
    }
  });
  entry.seconds = Math.round((Date.now() - started) / 100) / 10;
}
// together plays chains of steps at once, each chain in its order: cases on
// different cameras do not wait for one another.
const together = (...chains) => Promise.all(chains.map(async chain => { for (const play of chain) await play(); }));

// ---- The web page
const web = async () => { await page.reload(); await page.waitForSelector('#app:not([hidden])'); await page.waitForTimeout(1500); };
const tiles = async () => { await web(); await page.waitForSelector('#cameras .camera'); await page.waitForTimeout(!SHOTS ? 800 : 3000); };
const menu = async (name, item) => {
  await web(); // the page as it is now
  await page.locator('.camera', { hasText: name }).locator('button', { hasText: '⋯' }).click();
  await page.locator(item).click();
};
const closeDialogs = () => page.evaluate(() => document.querySelectorAll('dialog[open]').forEach(d => d.close()));
const openSettings = async name => {
  await menu(name, '#menu-settings');
  await page.waitForSelector('#settings-dialog[open] .setting');
  await page.waitForTimeout(1000);
};
const row = key => page.locator(`#settings-dialog .setting[data-key="${key}"]`);

// ---- Home Assistant
let haTokens, entryId, entities = [], removedAt = 0;
const ha = (method, path, body) => http(HA, method, path, body, { Authorization: `Bearer ${haTokens.access_token}` });
function haSocket(...messages) {
  return new Promise((resolve, reject) => {
    const socket = new WebSocket(HA.replace('http', 'ws') + '/api/websocket');
    const results = [];
    let answered = 0;
    const timer = setTimeout(() => { socket.close(); reject(new Error('Home Assistant websocket: no answer')); }, 30000);
    socket.onmessage = event => {
      const message = JSON.parse(event.data);
      if (message.type === 'auth_required') socket.send(JSON.stringify({ type: 'auth', access_token: haTokens.access_token }));
      if (message.type === 'auth_ok') messages.forEach((m, index) => socket.send(JSON.stringify({ id: index + 1, ...m })));
      if (message.type === 'result') {
        results[message.id - 1] = message.success ? message.result : { error: message.error };
        if (++answered === messages.length) { clearTimeout(timer); socket.close(); resolve(results); }
      }
    };
    socket.onerror = () => { clearTimeout(timer); reject(new Error('Home Assistant websocket failed')); };
  });
}
// haPoll makes Home Assistant read the bridge now instead of at its next poll.
const haPoll = () => entities.length && ha('POST', '/api/services/homeassistant/update_entity', { entity_id: entities[0].entity_id });
const refresh = async () => {
  await haPoll();
  entities = (await haSocket({ type: 'config/entity_registry/list' }))[0].filter(e => e.platform === 'netvue_bridge');
  return entities;
};
// entity finds one by domain, a part of the device's name and its translation
// key, or the first of several keys: the names of other versions.
function entity(domain, device, key) {
  const keys = [key].flat();
  const found = keys.map(k => entities.find(e => e.entity_id.startsWith(`${domain}.${device}`) && (k === undefined || e.translation_key === k)))
    .find(Boolean);
  expect(found, `no ${domain} ${key || ''} entity for ${device} (ha-entities.txt)`);
  return found.entity_id;
}
const haState = async id => (await ha('GET', `/api/states/${id}`)).json;
// haIs waits for an entity's state, asking Home Assistant to read the bridge
// now instead of at its next poll.
const haIs = (id, want, seconds = 60) => until(`${id} ${want}`, async () => {
  await ha('POST', '/api/services/homeassistant/update_entity', { entity_id: id });
  return (await haState(id)).state === String(want);
}, seconds);
const call = (service, id, data = {}) => ha('POST', `/api/services/${service.replace('.', '/')}`, { entity_id: id, ...data });
const haShot = async (name, path) => {
  if (!SHOTS) return;
  await haPage.goto(HA + path);
  await haPage.waitForTimeout(4000);
  await shot(name, haPage);
};
const DASHBOARD = '/netvue-bench/bench';
// The sensor of a camera without video: one per stream after 1.14, one per camera up to it.
const UNAVAILABLE = ['hd_unavailable', 'camera_unavailable'];
// flow plays a Home Assistant flow: each answer is sent to the form it gets.
// The step a flow reaches once the bridge has answered: since 1.17 a long wait
// (LAN search, Wi-Fi scan, Netvue login) is a progress step.
async function progressed(path, result) {
  for (let turn = 0; turn < 90 && result.type === 'progress'; turn++) {
    await sleep(500);
    result = await ok(ha('GET', `${path}/${result.flow_id}`));
  }
  return result;
}
async function flow(path, start, ...answers) {
  let result = await ok(ha('POST', path, start));
  for (const answer of answers) result = await progressed(path, await ok(ha('POST', `${path}/${result.flow_id}`, answer)));
  return result;
}
const subentry = type => ['/api/config/config_entries/subentries/flow', { handler: [entryId, type] }];

// ======================================================================
const browser = await chromium.launch({ args: ['--no-sandbox'] });
const context = await browser.newContext({ locale: 'en-US', viewport: { width: 1280, height: 900 } });
page = await context.newPage();
const pageErrors = [];
page.on('pageerror', error => pageErrors.push(error.message));

// ---------------------------------------------------------------- Web page
await step('base', 'Web: first visit creates the administrator', async () => {
  await page.goto(BRIDGE + '/');
  await page.waitForSelector('#setup:not([hidden])');
  await shot('web-setup');
  await page.fill('#setup-password', ADMIN);
  await page.fill('#setup-confirm', ADMIN);
  if (await page.isVisible('#setup-token')) await page.fill('#setup-token', TOKEN);
  await page.click('#setup button.primary');
  await page.waitForSelector('#app:not([hidden])');
  await shot('web-empty');
});

await step('web-login', 'Web: log out, wrong password refused, log in', async () => {
  await page.click('#open-user');
  await page.click('#logout');
  await page.waitForSelector('#login:not([hidden])');
  await page.fill('#login-password', 'not-the-password');
  await page.click('#login button.primary');
  await page.waitForSelector('#login-error:not(:empty)');
  await shot('web-login-refused');
  if (has(1, 19)) {
    await page.click('#login [data-forgot]');
    await page.waitForSelector('#forgot-dialog[open]');
    expect(await page.isHidden('#forgot') && (await page.textContent('#forgot-text')).includes('admin.json'),
      'the "Forgot password?" of the bridge password does not explain the reset on the server');
    await shot('web-forgot-bridge');
    await closeDialogs();
  }
  await page.fill('#login-password', ADMIN);
  await page.click('#login button.primary');
  await page.waitForSelector('#app:not([hidden])');
});

await step('web-login', 'Web: the administrator changes the password', async () => {
  await page.click('#open-user');
  await page.click('#open-account');
  await page.waitForSelector('#account-dialog[open]');
  await page.fill('#current-password', ADMIN);
  await page.fill('#changed-password', ADMIN_CHANGED);
  await shot('web-password');
  await page.click('#password button.primary');
  await page.waitForSelector('#password-done:not([hidden])');
  await closeDialogs();
  await page.click('#open-user');
  await page.click('#logout');
  await page.waitForSelector('#login:not([hidden])');
  await page.fill('#login-password', ADMIN_CHANGED);
  await page.click('#login button.primary');
  await page.waitForSelector('#app:not([hidden])');
});

await step('web-login', 'Web: the API is refused without the token', async () => {
  const reply = await http(BRIDGE, 'GET', '/api/v1/status');
  expect(reply.status === 401, `status without token: HTTP ${reply.status}`);
});

await step('web-cameras', 'Web: a search finds the three LAN cameras, not the reset ones', async () => {
  const found = await ok(api('POST', '/discovery'));
  const serials = found.cameras.map(c => c.metadata.serial_number).sort().join(' ');
  expect(serials === 'SN-ENTRY SN-GARAGE SN-GARDEN', `found: ${serials}`);
  await page.locator('#open-add:visible, #empty-add:visible').first().click();
  await page.waitForSelector('#camera-dialog[open]');
  await page.waitForTimeout(5000);
  await shot('web-add-camera');
  await closeDialogs();
  return serials;
});

await step('base', 'Web: Netvue account, wrong password refused, then accepted', async () => {
  await page.click('#open-user');
  await page.click('#open-cloud');
  await page.waitForSelector('#cloud-dialog[open]');
  await shot('web-accounts-none');
  await page.click('#add-account');
  await page.waitForSelector('#cloud-login-dialog[open]');
  await page.fill('#cloud-email', 'owner@example.com');
  await page.fill('#cloud-password', 'wrong-password');
  await page.click('#cloud-login-submit');
  await page.waitForSelector('#cloud-login-error:not(:empty)');
  await shot('web-account-refused');
  await page.fill('#cloud-password', 'owner-secret');
  await page.click('#cloud-login-submit');
  await until('the account connected', async () =>
    (await api('GET', '/status')).json.accounts.some(a => a.email === 'owner@example.com' && a.state === 'connected'), 40);
  await page.waitForTimeout(1500);
  await shot('web-accounts');
  await closeDialogs();
});

await step('base', 'Web: cameras are added by themselves, three on the LAN and one through the relay', async () => {
  since(1, 13, 'cameras added by themselves');
  for (const host of [GARDEN, ENTRY, GARAGE, CHALET]) await state(host, 'live');
  const cameras = (await api('GET', '/status')).json.cameras;
  expect(cameras.length === 4, `${cameras.length} cameras`);
  const garden = await camera(GARDEN);
  expect(garden.health.width === 1920 && garden.health.height === 1080, `main stream ${garden.health.width}x${garden.health.height}`);
  await until('the substream running', async () => ['live', 'connected'].includes((await camera(GARDEN)).sub_stream.state), 60);
  expect((await camera(CHALET)).cloud.access === 'owner' && (await camera(GARAGE)).cloud.access !== 'owner', 'owner and shared access');
});

await step('base', 'Web: cameras added by hand on a bridge that does not add them', async () => {
  if ((await api('GET', '/status')).json.cameras.length) throw new Absent('added by themselves');
  for (const [host, stream, name] of [[GARDEN, 'garden', 'Garden'], [ENTRY, 'entry', 'Entry'], [GARAGE, 'garage', 'Garage']]) {
    await ok(api('POST', '/cameras', { host, stream_name: stream, name }));
    await state(host, 'live');
  }
});

await step('web-cameras', 'Web: the camera list and its images', async () => {
  await tiles();
  await shot('web-cameras');
  await still(GARDEN, 'still-garden');
  if (stateOf(await camera(CHALET)) === 'live') {
    // Its only stream, in full size: the one still the bridge scales down.
    // The simulated camera shows a 64×64 colour until its video is encoded.
    await until('the video of the relay camera', async () => (await camera(CHALET)).health.width > 64);
    await still(CHALET, 'still-chalet-relay');
  }
});

await step('web-cameras', 'Web: settings, addresses and live view dialogs', async () => {
  await openSettings('Garden');
  await shot('web-settings');
  await page.locator('#settings-dialog').evaluate(d => d.scrollTo(0, d.scrollHeight));
  await shot('web-settings-bottom');
  await closeDialogs();
  await menu('Garden', '#menu-urls');
  await page.waitForSelector('#urls-dialog[open]');
  await shot('web-addresses');
  await closeDialogs();
  await page.locator('.camera', { hasText: 'Garden' }).locator('img, video, .preview, .view').first().click({ timeout: 5000 });
  await page.waitForSelector('#live-dialog[open]', { timeout: 5000 });
  await page.waitForTimeout(4000);
  await shot('web-live');
  await closeDialogs();
});

await step('web-settings', 'Web: switches, a list and a slider of the settings panel reach the camera', async () => {
  await openSettings('Garden');
  await row('flip').locator('input').check();
  await applied(GARDEN, 'flip', true);
  await row('night_vision').locator('select').selectOption('always');
  await applied(GARDEN, 'night_vision', 'always');
  await row('status_light').locator('input').uncheck();
  await applied(GARDEN, 'status_light', false);
  await row('speaker_volume').locator('input').evaluate(range => {
    range.value = 35;
    range.dispatchEvent(new Event('input'));
    range.dispatchEvent(new Event('change'));
  });
  await applied(GARDEN, 'speaker_volume', 35);
  const reported = (await simulated('garden')).reported;
  expect(reported.flip === true && reported.nightVisionMode === 1 && reported.statusLight === false && reported.speakerVolume === 35,
    `the camera reports ${JSON.stringify(reported)}`);
  await shot('web-settings-changed');
  await closeDialogs();
  if (SHOTS) await sleep(8000); // the turned grey image is encoded, then a key frame
  await still(GARDEN, 'still-garden-flipped-night');
  await setting(GARDEN, 'flip', false);
  await setting(GARDEN, 'night_vision', 'auto');
  await setting(GARDEN, 'status_light', true);
  await applied(GARDEN, 'status_light', true);
  expect(stateOf(await camera(GARDEN)) === 'live', 'the stream stopped during the settings');
});

await step('web-settings', 'Web: detection settings, schedule and zones', async () => {
  await setting(GARDEN, 'motion_sensitivity', 80);
  await applied(GARDEN, 'motion_sensitivity', 80);
  await setting(GARDEN, 'motion_detection', false);
  await applied(GARDEN, 'motion_detection', false);
  await setting(GARDEN, 'motion_detection', true);
  const zones = await valueOf(GARDEN, 'motion_zones');
  const schedule = await valueOf(GARDEN, 'motion_schedule');
  await setting(GARDEN, 'alert_person', true);
  await applied(GARDEN, 'alert_person', true);
  await setting(GARDEN, 'alert_pause', '60');
  await applied(GARDEN, 'alert_pause', '60');
  return `zones ${JSON.stringify(zones)}, schedule ${JSON.stringify(schedule)}`;
});

await step('web-settings', 'Web: a shared camera refuses its owner\'s settings', async () => {
  const reply = await api('PUT', `/cameras/${GARAGE}/cloud/settings/flip`, { value: true });
  expect(reply.status >= 400 && reply.status < 500, `flip on a shared camera: HTTP ${reply.status}`);
  await openSettings('Garage');
  await shot('web-settings-shared');
  await closeDialogs();
  return `HTTP ${reply.status} ${reply.json?.error || ''}`;
});

await step('web-settings', 'Web: sleep and wake from the settings panel', async () => {
  await openSettings('Entry');
  await row('sleep').locator('input').check();
  try {
    await state(ENTRY, 'asleep', 40);
    await closeDialogs();
    expect((await simulated('entry')).streaming === 0, 'the sleeping camera still streams');
    await tiles();
    await shot('web-asleep');
  } finally {
    await setting(ENTRY, 'sleep', false);
  }
  await state(ENTRY, 'live');
});

// Three cameras at once, each with its own cases in their order.
const entryCases = [
  () => step('web-settings', 'Web: a sleep schedule puts the camera to sleep, clearing it wakes it', async () => {
    // A slot of today around now, in the camera's time zone.
    const clock = new Intl.DateTimeFormat('en-GB', { timeZone: 'Europe/Paris', weekday: 'short', hour: '2-digit', minute: '2-digit', hour12: false })
      .formatToParts(new Date());
    const part = type => clock.find(p => p.type === type).value;
    const hour = Number(part('hour')) % 24;
    const slot = { days: [part('weekday').toLowerCase()], start: `${String(hour).padStart(2, '0')}:00`, end: `${String((hour + 1) % 24).padStart(2, '0')}:59` };
    await setting(ENTRY, 'sleep_schedule', slot);
    try {
      await state(ENTRY, 'asleep', 60);
    } finally {
      await setting(ENTRY, 'sleep_schedule', null);
      await until('the camera awake', async () => !(await simulated('entry')).asleep, 60);
      await state(ENTRY, 'live', 200);
    }
    return JSON.stringify(slot);
  }),
  () => step('web-settings', 'Web: another Wi-Fi network for the camera', async () => {
    await ok(api('POST', `/cameras/${ENTRY}/cloud/commands/change_wifi`, { ssid: 'Home-guests', password: 'guests-password' }));
    await until('the camera on Home-guests', async () => (await simulated('entry')).reported.netStatus.wifiSsid === 'Home-guests', 40);
    await state(ENTRY, 'live');
  }),
  () => step('web-faults', 'Web: a dropped session and a failed login reconnect', async () => {
    const before = (await camera(ENTRY)).health.reconnection_count;
    await control('/cameras/entry/drop');
    await until('a reconnection', async () => (await camera(ENTRY)).health.reconnection_count > before, 60);
    await state(ENTRY, 'live');
    const logins = (await simulated('entry')).logins;
    await ok(control('/cameras/entry/fault/login/close-connection'));
    // The refused login, then the one that works.
    await until('two more logins', async () => (await simulated('entry')).logins >= logins + 2, 60);
    await state(ENTRY, 'live');
  }),
  () => step('web-faults', 'Web: video lost on an open session is detected, then recovered', async () => {
    await control('/cameras/entry/degrade/no-video');
    try {
      await until('the stream not live', async () => stateOf(await camera(ENTRY)) !== 'live', 90);
    } finally {
      await control('/cameras/entry/degrade/normal');
    }
    await state(ENTRY, 'live', 150);
  }),
  () => step('web-faults', 'Web: a camera that refuses the session (too many sessions) is tried again', async () => {
    await ok(control('/cameras/entry/fault/live/sessions-limit'));
    await until('the refusal seen', async () => stateOf(await camera(ENTRY)) !== 'live', 60);
    const refused = await camera(ENTRY);
    await locked(async () => { await tiles(); await shot('web-session-refused'); });
    await state(ENTRY, 'live', 150);
    return `${refused.state} ${refused.cause || ''} ${refused.error || ''}`.trim();
  }),
];
const gardenCases = [
  () => step('web-faults', 'Web: reboot, the camera leaves then its video is back', async () => {
    const before = (await camera(GARDEN)).health.reconnection_count;
    const away = until('the camera away', async () => (await simulated('garden')).away, 30);
    away.catch(() => {}); // awaited below, after the command
    await ok(api('POST', `/cameras/${GARDEN}/cloud/commands/reboot`));
    await away;
    await until('the video lost', async () => stateOf(await camera(GARDEN)) !== 'live', 60);
    await locked(async () => { await tiles(); await shot('web-rebooting'); });
    await state(GARDEN, 'live');
    expect((await camera(GARDEN)).health.reconnection_count > before, 'no reconnection counted');
  }),
  () => step('web-settings', 'Web: firmware update installs the offered version', async () => {
    const offered = (await camera(GARDEN)).cloud.firmware;
    expect(offered.installed === '4203411735' && offered.latest === '4203411801', `firmware ${JSON.stringify(offered)}`);
    await ok(api('POST', `/cameras/${GARDEN}/cloud/commands/install_firmware`));
    await until('the new version', async () => (await simulated('garden')).reported.romVersion === '4203411801', 90);
    await state(GARDEN, 'live');
    await until('the bridge showing it', async () => (await camera(GARDEN)).cloud.firmware.installed === '4203411801', 90);
  }),
  () => step('web-settings', 'Web: SD card formatting and the Wi-Fi networks the camera sees', async () => {
    await ok(api('POST', `/cameras/${GARDEN}/cloud/commands/format_sd`));
    await until('the card formatted', async () => (await simulated('garden')).reported.extStorage.status === 1, 30);
    const scan = await ok(api('POST', `/cameras/${GARDEN}/cloud/commands/scan_wifi`));
    const names = scan.result.networks.map(n => n.ssid).join(', ');
    expect(names === 'Home, Home-guests', `networks: ${names}`);
    return names;
  }),
];
const garageCases = [
  () => step('web-faults', 'Web: an unplugged camera is unavailable, then back when plugged', async () => {
    await control('/cameras/garage/power/off');
    try {
      await state(GARAGE, 'unavailable');
      await locked(async () => { await tiles(); await shot('web-unavailable'); });
    } finally {
      await control('/cameras/garage/power/on');
    }
    await state(GARAGE, 'live');
  }),
  () => step('web-faults', 'Web: a camera cut from the local network moves to the relay, then comes back', async () => {
    since(1, 13, 'relay');
    // Through the relay the bridge knows the camera by its serial number.
    const relayed = 'relay-SN-GARAGE';
    await control('/cameras/garage/lan/off');
    try {
      await state(relayed, 'live', 150);
      expect(stateOf(await camera(GARAGE)) === 'absent', 'the camera is listed twice, by its address and by its relay');
      await locked(async () => { await tiles(); await shot('web-moved-to-relay'); });
    } finally {
      await control('/cameras/garage/lan/on');
    }
    await state(GARAGE, 'live', 150);
    expect(stateOf(await camera(relayed)) === 'absent', 'the camera is still listed by its relay');
    }, true),
  () => step('web-settings', 'Web: the Wi-Fi signal the camera reports reaches the bridge', async () => {
    await control('/cameras/garage/signal/-83');
    await until('the signal', async () => (await camera(GARAGE)).cloud.wifi_signal_dbm === -83, 90);
  }),
];
const chaletCases = [
  () => step('web-faults', 'Web: the relay tells a session that another client joined, then ends it', async () => {
    since(1, 13, 'relay');
    await ok(control('/cameras/chalet/relay/rejoin'));
    await sleep(6000);
    expect(stateOf(await camera(CHALET)) === 'live', 'the video stopped when another client joined');
    const relayed = (await simulated('chalet')).relay_logins;
    await ok(control('/cameras/chalet/relay/stop'));
    await until('a new session through the relay', async () => (await simulated('chalet')).relay_logins > relayed, 90);
    await state(CHALET, 'live');
  }),
];
await together(entryCases, gardenCases, garageCases, chaletCases);

await step('web-faults', 'Web: cloud outage, slow cloud and expired logins', async () => {
  await control('/cloud/down');
  let reply;
  try {
    reply = await api('PUT', `/cameras/${GARDEN}/cloud/settings/status_light`, { value: false });
    expect(reply.status === 502, `setting during the outage: HTTP ${reply.status} ${reply.text.slice(0, 120)}`);
    expect(stateOf(await camera(GARDEN)) === 'live', 'video stopped with the cloud');
    await openSettings('Garden').catch(() => {});
    await shot('web-cloud-outage');
    await closeDialogs();
  } finally {
    await control('/cloud/up');
  }
  await control('/cloud/delay/2s');
  try {
    await setting(GARDEN, 'status_light', false);
  } finally {
    await control('/cloud/delay/0s');
  }
  await control('/cloud/expire-tokens');
  await setting(GARDEN, 'status_light', true);
  await applied(GARDEN, 'status_light', true);
  return `outage: HTTP 502 ${reply.json?.error || ''}`;
});

await step('web-accounts', 'Web: sharing, an unknown user refused, a share made, paused and stopped', async () => {
  since(1, 11, 'sharing');
  await until('the owner account read again', async () => (await camera(GARDEN)).cloud.access === 'owner', 90);
  await menu('Garden', '#menu-sharing');
  await page.waitForSelector('#share-dialog[open]');
  await page.waitForTimeout(1500);
  await shot('web-sharing');
  await page.fill('#share-user', 'nobody@example.com');
  await page.click('#share-add button.primary');
  await page.waitForSelector('#share-add-error:not(:empty)');
  await shot('web-sharing-refused');
  await page.fill('#share-user', 'neighbour@example.com');
  await page.click('#share-add button.primary');
  const share = await until('the share', async () =>
    (await api('GET', `/cameras/${GARDEN}/cloud/shares`)).json.shares.find(s => s.user === 'neighbour'), 30);
  await page.waitForTimeout(1500);
  await shot('web-sharing-added');
  await closeDialogs();
  await ok(api('PUT', `/cameras/${GARDEN}/cloud/shares/${share.id}`, { enabled: false }));
  const paused = (await ok(api('GET', `/cameras/${GARDEN}/cloud/shares`))).shares.find(s => s.id === share.id);
  expect(paused.enabled === false, 'the share is not paused');
  await ok(api('DELETE', `/cameras/${GARDEN}/cloud/shares/${share.id}`));
  expect(!(await ok(api('GET', `/cameras/${GARDEN}/cloud/shares`))).shares.some(s => s.id === share.id), 'the share is still there');
});

await step('web-accounts', 'Web: a second Netvue account, then removed', async () => {
  since(1, 11, 'several accounts');
  await ok(api('PUT', '/cloud/accounts', { email: 'guest@example.com', password: 'guest-secret' }));
  await page.click('#open-user');
  await page.click('#open-cloud');
  await page.waitForSelector('#cloud-dialog[open]');
  await page.waitForTimeout(1500);
  await shot('web-accounts-two');
  await page.click('button[aria-label="Remove guest@example.com"]');
  await page.click('#confirm-ok');
  await until('the account removed', async () => !(await api('GET', '/status')).json.accounts.some(a => a.email === 'guest@example.com'), 30);
  await closeDialogs();
  expect(stateOf(await camera(GARDEN)) === 'live', 'the owner\'s camera stopped');
}, true);

await step('web-accounts', 'Web: sign-up of a new Netvue account', async () => {
  since(1, 11, 'sign-up');
  await page.click('#open-user');
  await page.click('#open-cloud');
  await page.waitForSelector('#cloud-dialog[open]');
  await page.click('#add-account');
  await page.waitForSelector('#cloud-login-dialog[open]');
  await page.click('#tab-signup');
  await page.fill('#signup-email', 'new@example.com');
  await page.fill('#signup-password', 'Signup-pass-1');
  await page.fill('#signup-confirm', 'Signup-pass-1');
  await shot('web-signup');
  await page.click('#cloud-signup button.primary');
  await until('the new account', async () =>
    (await api('GET', '/status')).json.accounts.some(a => a.email === 'new@example.com' && a.state === 'connected'), 40);
  await closeDialogs();
  await ok(api('DELETE', '/cloud/accounts/' + encodeURIComponent('new@example.com')));
}, true);

await step('web-accounts', 'Web: forgotten Netvue password, Netvue asked for its e-mail', async () => {
  since(1, 19, 'forgotten password');
  await page.click('#open-user');
  await page.click('#open-cloud');
  await page.waitForSelector('#cloud-dialog[open]');
  await page.click('#add-account');
  await page.waitForSelector('#cloud-login-dialog[open]');
  await page.fill('#cloud-email', 'nobody@example.com');
  await page.click('#cloud-login [data-forgot]');
  await page.waitForSelector('#forgot-dialog[open]');
  // The same button as the bridge password's, another content: the e-mail typed is kept.
  expect(await page.inputValue('#forgot-email') === 'nobody@example.com', 'the e-mail typed is not kept');
  await page.click('#forgot button.primary');
  await page.waitForSelector('#forgot-error:not(:empty)');
  await page.fill('#forgot-email', 'guest@example.com');
  await page.click('#forgot button.primary');
  await page.waitForSelector('#forgot-done:not(:empty)');
  await shot('web-forgot-netvue');
  await closeDialogs();
}, true);

await step('web-cameras', 'Web: setup of a reset camera, Wi-Fi QR code, search and binding', async () => {
  since(1, 10, 'camera setup');
  await page.click('#open-add');
  await page.waitForSelector('#camera-dialog[open]');
  await page.click('#tab-new');
  await page.fill('#new-serial', '1234567890123456');
  await shot('web-new-serial');
  await page.click('#new-next');
  await page.fill('#new-name', 'Workshop');
  await page.fill('#new-ssid', 'Home');
  await page.fill('#new-password', 'home-password');
  await shot('web-new-network');
  await page.click('#new-next');
  await page.waitForSelector('#new-qr:visible', { timeout: 20000 });
  await shot('web-new-qr');
  // The camera reads the QR code the page shows.
  await ok(control('/cameras/new/scan', 'Home\nhome-password\nen\n'));
  await page.click('#new-next');
  await page.waitForTimeout(3000);
  await shot('web-new-searching');
  // Before revision 38, a search the bridge runs by itself refused this one, and
  // the page offered to search again; since then this one waits for it (#191).
  let refusals = 0;
  await until('the camera bound', async () => {
    if ((await simulated('new')).owner === 'owner_a') return true;
    if (await page.isVisible('#new-camera-error:not(:empty)') && await page.isEnabled('#new-next')) {
      refusals++;
      await shot('web-new-search-refused');
      await page.click('#new-next');
    }
    return false;
  }, 200);
  await state(WORKSHOP, 'live', 200);
  await until('the page done', async () => !(await page.isVisible('#camera-dialog[open]')) || page.isVisible('#new-progress'), 60);
  await page.waitForTimeout(4000);
  await closeDialogs();
  const name = (await camera(WORKSHOP)).name;
  expect(name === 'Workshop', `the camera is named ${name}`);
  expect(!refusals || bridge.revision < 38, `the search was refused ${refusals} time(s)`);
  if (refusals) return `the search was refused ${refusals} time(s) before it ran`;
  await tiles();
  await shot('web-cameras-after-setup');
});

await step('web-cameras', 'Web: rename, substream only, stop and start', async () => {
  await ok(api('PATCH', `/cameras/${ENTRY}`, { name: 'Front door' }));
  expect((await camera(ENTRY)).name === 'Front door', 'the name did not change');
  await ok(api('PATCH', `/cameras/${ENTRY}`, { name: 'Entry', quality: 'sd' }));
  await until('the SD stream', async () => (await camera(ENTRY)).health.width === 640, 90);
  await ok(api('PATCH', `/cameras/${ENTRY}`, { quality: 'hd' }));
  await until('the HD stream', async () => (await camera(ENTRY)).health.width === 1920, 90);
  await ok(api('POST', `/cameras/${ENTRY}/stop`));
  try {
    await state(ENTRY, 'stopped', 30);
    await tiles();
    await shot('web-stopped');
  } finally {
    await api('POST', `/cameras/${ENTRY}/start`);
  }
  await state(ENTRY, 'live');
});

await step('web-cameras', 'Web: a camera removed from the menu, then added again by its address', async () => {
  await tiles();
  await menu('Garage', '#menu-remove');
  await page.waitForSelector('#confirm-dialog[open]');
  await shot('web-remove');
  await page.click('#confirm-ok');
  await until('the camera removed', async () => stateOf(await camera(GARAGE)) === 'absent', 30);
  await sleep(3000);
  expect(stateOf(await camera(GARAGE)) === 'absent', 'a removed camera came back by itself');
  await ok(api('POST', '/cameras', { host: GARAGE, stream_name: 'garage', name: 'Garage' }));
  await state(GARAGE, 'live');
  await tiles();
  await shot('web-end-of-web-part');
});

// ---------------------------------------------------------- Home Assistant
const haContext = await browser.newContext({ locale: 'en-US', viewport: { width: 1280, height: 900 } });
haPage = await haContext.newPage();

await step('ha-base', 'HA: first start, its user is created', async () => {
  await until('Home Assistant', async () => (await http(HA, 'GET', '/api/onboarding')).status === 200, 180);
  await haPage.goto(HA + '/');
  await haPage.waitForTimeout(3000);
  await shot('ha-onboarding', haPage);
  const client = HA + '/';
  const user = await ok(http(HA, 'POST', '/api/onboarding/users',
    { client_id: client, name: 'Bench', username: 'bench', password: 'bench-password', language: 'en' }));
  haTokens = await ok(http(HA, 'POST', '/auth/token',
    new URLSearchParams({ client_id: client, grant_type: 'authorization_code', code: user.auth_code })));
  await ok(ha('POST', '/api/onboarding/core_config', {}));
  await ok(ha('POST', '/api/onboarding/analytics', {}));
  await ok(ha('POST', '/api/onboarding/integration', { client_id: client, redirect_uri: client }));
  await haContext.addInitScript(([tokens, url]) => localStorage.setItem('hassTokens', JSON.stringify(
    { ...tokens, hassUrl: url, clientId: url + '/', expires: Date.now() + tokens.expires_in * 1000 })), [haTokens, HA]);
});

// The bridge's URL and token in its form: in a "connection" section up to 1.18.
let connection = input => input;
await step('ha-base', 'HA: Netvue Bridge added, a wrong token refused first', async () => {
  const path = '/api/config/config_entries/flow';
  const form = await ok(ha('POST', path, { handler: 'netvue_bridge', show_advanced_options: true }));
  if (form.data_schema.some(field => field.name === 'connection')) connection = input => ({ connection: input });
  const wrong = await ok(ha('POST', `${path}/${form.flow_id}`, connection({ url: BRIDGE, api_token: 'not-the-token-0123456789' })));
  expect(wrong.type === 'form' && wrong.errors?.base, `wrong token: ${JSON.stringify(wrong).slice(0, 200)}`);
  const created = await ok(ha('POST', `${path}/${form.flow_id}`, connection({ url: BRIDGE, api_token: TOKEN })));
  expect(created.type === 'create_entry', `flow: ${JSON.stringify(created).slice(0, 300)}`);
  entryId = created.result.entry_id;
  const again = await flow(path, { handler: 'netvue_bridge', show_advanced_options: true }, connection({ url: BRIDGE, api_token: TOKEN }));
  expect(again.type === 'abort', `the same bridge twice: ${again.type} ${again.reason || ''}`);
  return `wrong token: ${wrong.errors.base}; twice: ${again.reason}`;
});

await step('ha-base', 'HA: the cameras and their entities follow the bridge', async () => {
  const hosts = (await api('GET', '/status')).json.cameras.length;
  await until('the cameras', async () => (await refresh()).filter(e => e.entity_id.startsWith('camera.')).length >= hosts, 150);
  const domains = {};
  for (const e of entities) domains[e.entity_id.split('.')[0]] = (domains[e.entity_id.split('.')[0]] || 0) + 1;
  writeFileSync(`${OUT}/ha-entities.txt`, entities.map(e => `${e.entity_id}\t${e.translation_key || ''}`).sort().join('\n') + '\n');
  await until('the Garden camera available', async () => !['unavailable', 'unknown'].includes((await haState(entity('camera', 'garden'))).state), 90);
  await haShot('ha-integration', '/config/integrations/integration/netvue_bridge');
  // The form that adds a bridge, which Reconfigure shows too; Home Assistant asks first.
  if (SHOTS) {
    await haPage.goto(HA + '/config/integrations/dashboard/add?domain=netvue_bridge');
    await haPage.getByRole('button', { name: 'OK' }).click();
    await haPage.waitForTimeout(4000);
    await shot('ha-bridge-form', haPage);
  }
  return `${hosts} cameras: ` + Object.entries(domains).map(([domain, count]) => `${count} ${domain}`).join(', ');
});

await step('ha-base', 'HA: a dashboard of the cameras, and the device page', async () => {
  const cameras = entities.filter(e => e.entity_id.startsWith('camera.')).map(e => e.entity_id).sort();
  const rows = ['binary_sensor.garden_hd_stream_unavailable', 'binary_sensor.garden_camera_unavailable', 'sensor.garden_camera_state', 'switch.garden_sleep_mode', 'switch.garden_flip_image',
    'switch.garden_status_light', 'select.garden_night_vision', 'number.garden_speaker_volume', 'sensor.garden_wi_fi_signal', 'update.garden_firmware']
    .filter(id => entities.some(e => e.entity_id === id && !e.disabled_by));
  const config = { views: [{ title: 'Bench', path: 'bench', cards: [
    { type: 'grid', columns: 3, square: false, cards: cameras.map(id => ({ type: 'picture-entity', entity: id, camera_view: 'auto' })) },
    { type: 'entities', title: 'Garden', entities: rows },
    { type: 'entities', title: 'Cameras', entities: entities.filter(e => e.translation_key === 'diagnostic' || UNAVAILABLE.includes(e.translation_key)).map(e => e.entity_id).sort() },
  ] }] };
  const [created] = await haSocket(
    { type: 'lovelace/dashboards/create', url_path: 'netvue-bench', title: 'Bench', mode: 'storage', show_in_sidebar: true, require_admin: false });
  const [saved] = await haSocket({ type: 'lovelace/config/save', url_path: 'netvue-bench', config });
  expect(!created?.error && !saved?.error, `dashboard: ${JSON.stringify(created?.error || saved?.error)}`);
  await haShot('ha-dashboard', DASHBOARD);
  await haShot('ha-repairs', '/config/repairs');
  const [devices] = await haSocket({ type: 'config/device_registry/list' });
  const garden = devices.find(d => (d.name_by_user || d.name) === 'Garden');
  expect(garden, 'no Garden device');
  await haShot('ha-device-garden', `/config/devices/device/${garden.id}`);
});

await step('ha-entities', 'HA: the camera image through Home Assistant', async () => {
  const id = entity('camera', 'garden');
  const response = await until('the image', async () => {
    const reply = await fetch(`${HA}/api/camera_proxy/${id}`, { headers: { Authorization: `Bearer ${haTokens.access_token}` } });
    return reply.status === 200 && reply;
  }, 90);
  const image = Buffer.from(await response.arrayBuffer());
  expect(image.length > 2000 && image[0] === 0xff && image[1] === 0xd8, `not a JPEG (${image.length} bytes)`);
  writeFileSync(`${OUT}/ha-camera-garden.jpg`, image);
  note('ha-camera-garden.jpg');
});

await step('ha-entities', 'HA: switches, a number, a list and a text change the camera', async () => {
  await ok(call('switch.turn_off', entity('switch', 'garden', 'status_light')));
  await until('the status light off on the camera', async () => (await simulated('garden')).reported.statusLight === false, 40);
  await haIs(entity('switch', 'garden', 'status_light'), 'off');
  await ok(call('switch.turn_on', entity('switch', 'garden', 'flip')));
  await until('the flip on the camera', async () => (await simulated('garden')).reported.flip === true, 40);
  await ok(call('number.set_value', entity('number', 'garden', 'speaker_volume'), { value: 20 }));
  await until('the volume on the camera', async () => (await simulated('garden')).reported.speakerVolume === 20, 40);
  const night = entity('select', 'garden', 'night_vision');
  const option = (await haState(night)).attributes.options.find(o => /always/i.test(o));
  await ok(call('select.select_option', night, { option }));
  await until('night vision on the camera', async () => (await simulated('garden')).reported.nightVisionMode === 1, 40);
  await ok(call('text.set_value', entity('text', 'garden', 'name'), { value: 'Garden east' }));
  await applied(GARDEN, 'name', 'Garden east', 60);
  await haShot('ha-dashboard-settings-changed', DASHBOARD);
  await ok(call('text.set_value', entity('text', 'garden', 'name'), { value: 'Garden' }));
  await ok(call('switch.turn_off', entity('switch', 'garden', 'flip')));
  await ok(call('select.select_option', night, { option: (await haState(night)).attributes.options.find(o => /auto/i.test(o)) }));
  await ok(call('switch.turn_on', entity('switch', 'garden', 'status_light')));
  await until('the settings back', async () => {
    const reported = (await simulated('garden')).reported;
    return reported.flip === false && reported.nightVisionMode === 0 && reported.statusLight === true;
  }, 60);
});

await step('ha-entities', 'HA: a setting changed in the web page shows in Home Assistant', async () => {
  await setting(GARDEN, 'startup_tone', false);
  await haIs(entity('switch', 'garden', 'startup_tone'), 'off');
  await setting(GARDEN, 'startup_tone', true);
  await haIs(entity('switch', 'garden', 'startup_tone'), 'on');
});

await step('ha-entities', 'HA: sleep and wake from Home Assistant', async () => {
  await ok(call('switch.turn_on', entity('switch', 'entry', 'sleep')));
  try {
    await state(ENTRY, 'asleep', 40);
    await haShot('ha-dashboard-asleep', DASHBOARD);
  } finally {
    await call('switch.turn_off', entity('switch', 'entry', 'sleep'));
  }
  await state(ENTRY, 'live');
});

// Three cameras at once.
await together(
  [() => step('ha-entities', 'HA: buttons restart the session and reboot the camera', async () => {
    const before = (await simulated('garden')).logins;
    await ok(call('button.press', entity('button', 'garden', 'restart_session')));
    await until('a new session', async () => (await simulated('garden')).logins > before, 60);
    await state(GARDEN, 'live');
    const away = until('the camera away', async () => (await simulated('garden')).away, 30);
    away.catch(() => {}); // awaited below, after the command
    await ok(call('button.press', entity('button', 'garden', 'reboot')));
    await away;
    await state(GARDEN, 'live', 150);
  })],
  [() => step('ha-entities', 'HA: a firmware update is offered, then installed from Home Assistant', async () => {
    await control('/cameras/entry/firmware/4203411802');
    const update = entity('update', 'entry');
    await haIs(update, 'on', 120);
    await locked(() => haShot('ha-firmware-offered', DASHBOARD));
    await ok(call('update.install', update));
    await until('the new version on the camera', async () => (await simulated('entry')).reported.romVersion === '4203411802', 90);
    await state(ENTRY, 'live', 150);
    await haIs(update, 'off', 120);
  })],
  [() => step('ha-entities', 'HA: an unplugged camera is reported, and its Wi-Fi signal where that sensor is on', async () => {
    const problem = entity('binary_sensor', 'garage', UNAVAILABLE);
    await control('/cameras/garage/signal/-58'); // read by the bridge during what follows
    await control('/cameras/garage/power/off');
    try {
      await haIs(problem, 'on', 150);
      await locked(() => haShot('ha-dashboard-unavailable', DASHBOARD));
    } finally {
      await control('/cameras/garage/power/on');
    }
    await haIs(problem, 'off', 150);
    const signal = entities.find(e => e.entity_id.startsWith('sensor.garage') && e.translation_key === 'wifi_signal');
    if (!signal || signal.disabled_by) return 'the Wi-Fi signal sensor is off by default: not checked';
    await haIs(signal.entity_id, -58, 120);
  })],
);

await step('ha-flows', 'HA: a Netvue account added from Home Assistant, wrong password refused first', async () => {
  since(1, 11, 'several accounts');
  const [path, start] = subentry('account');
  const menuStep = await ok(ha('POST', path, start));
  const form = await ok(ha('POST', `${path}/${menuStep.flow_id}`, { next_step_id: 'login' }));
  const wrong = await progressed(path, await ok(ha('POST', `${path}/${form.flow_id}`, { email: 'guest@example.com', password: 'wrong-password' })));
  expect(wrong.type === 'form' && wrong.errors?.base, `wrong password: ${JSON.stringify(wrong).slice(0, 200)}`);
  const done = await progressed(path, await ok(ha('POST', `${path}/${form.flow_id}`, { email: 'guest@example.com', password: 'guest-secret' })));
  expect(['create_entry', 'abort'].includes(done.type), `flow: ${JSON.stringify(done).slice(0, 200)}`);
  await until('the account in the bridge', async () => (await api('GET', '/status')).json.accounts.some(a => a.email === 'guest@example.com' && a.state === 'connected'), 40);
  await haShot('ha-integration-two-accounts', '/config/integrations/integration/netvue_bridge');
  await ok(api('DELETE', '/cloud/accounts/' + encodeURIComponent('guest@example.com')));
  return `wrong password: ${wrong.errors.base}`;
}, true);

await step('ha-flows', 'HA: forgotten Netvue password from Home Assistant', async () => {
  since(1, 19, 'forgotten password');
  const [path, start] = subentry('account');
  const menuStep = await ok(ha('POST', path, start));
  expect(menuStep.menu_options?.includes('forgot'), `menu: ${JSON.stringify(menuStep.menu_options)}`);
  const form = await ok(ha('POST', `${path}/${menuStep.flow_id}`, { next_step_id: 'forgot' }));
  const unknown = await progressed(path, await ok(ha('POST', `${path}/${form.flow_id}`, { email: 'nobody@example.com' })));
  expect(unknown.type === 'form' && unknown.errors?.base === 'no_account', `unknown e-mail: ${JSON.stringify(unknown).slice(0, 200)}`);
  const done = await progressed(path, await ok(ha('POST', `${path}/${form.flow_id}`, { email: 'guest@example.com' })));
  expect(done.type === 'abort' && done.reason === 'reset_email_sent', `flow: ${JSON.stringify(done).slice(0, 200)}`);
}, true);

await step('ha-flows', 'HA: setup of a reset camera from Home Assistant', async () => {
  since(1, 10, 'camera setup');
  const [path, start] = subentry('camera');
  let result = await ok(ha('POST', path, start));
  const send = async answer => { result = await ok(ha('POST', `${path}/${result.flow_id}`, answer)); };
  await send({ next_step_id: 'new' });
  await send({ serial: '6543210987654321' });
  expect(result.step_id === 'network', `after the serial: ${result.step_id} ${JSON.stringify(result.errors)}`);
  await send({ name: 'Shed', link: 'wifi', wifi_ssid: 'Home', wifi_password: 'home-password', quality: 'hd' });
  expect(result.step_id === 'code', `after the network: ${result.step_id} ${JSON.stringify(result.errors)}`);
  const qr = String(result.description_placeholders?.qr || '').match(/data:image\/png;base64,([A-Za-z0-9+/=]+)/);
  if (qr) {
    writeFileSync(`${OUT}/ha-new-camera-qr.png`, Buffer.from(qr[1], 'base64'));
    note('ha-new-camera-qr.png');
  }
  await ok(control('/cameras/new2/scan', 'Home\nhome-password\nen\n'));
  await send({});
  // Before revision 38, a search the bridge runs by itself refused this one: the
  // form came back with its error, and Next searched again.
  let refusals = 0;
  for (let turn = 0; turn < 120 && result.type !== 'create_entry' && result.type !== 'abort'; turn++) {
    await sleep(2000);
    if (result.type === 'progress') result = await ok(ha('GET', `${path}/${result.flow_id}`));
    else if (result.type === 'form' && result.step_id === 'code' && refusals < 8) {
      if (Object.keys(result.errors || {}).length) refusals++;
      await send({});
    } else break;
  }
  expect(result.type === 'create_entry', `flow ended on ${result.type} ${result.step_id || result.reason || ''} ${JSON.stringify(result.errors || {})}`);
  await state(SHED, 'live', 200);
  expect((await simulated('new2')).owner === 'owner_a', 'the camera is not bound to the account');
  await until('its camera entity', async () => (await refresh()).some(e => e.entity_id.startsWith('camera.shed')), 120);
  await haShot('ha-integration-after-setup', '/config/integrations/integration/netvue_bridge');
  expect(!refusals || bridge.revision < 38, `the search was refused ${refusals} time(s)`);
  if (refusals) return `the search was refused ${refusals} time(s) before it ran`;
});

await step('ha-flows', 'HA: a camera removed in Home Assistant leaves the bridge and stays away', async () => {
  if (stateOf(await camera(CHALET)) === 'absent') throw new Absent('no relay camera');
  const [list] = await haSocket({ type: 'config_entries/subentries/list', entry_id: entryId });
  const chalet = list.find(s => /chalet/i.test(s.title));
  expect(chalet, `no Chalet subentry among ${list.map(s => s.title).join(', ')}`);
  const [deleted] = await haSocket({ type: 'config_entries/subentries/delete', entry_id: entryId, subentry_id: chalet.subentry_id });
  expect(!deleted?.error, `delete: ${JSON.stringify(deleted?.error)}`);
  await until('the camera gone from the bridge', async () => stateOf(await camera(CHALET)) === 'absent', 90);
  removedAt = Date.now(); // checked again at the end, a check of the cameras later
});

await step('ha-flows', 'HA: a camera removed from the bridge leaves Home Assistant, added again it comes back', async () => {
  await ok(api('DELETE', `/cameras/${GARAGE}`));
  await until('the camera gone', async () => !(await refresh()).some(e => e.entity_id.startsWith('camera.garage')), 150);
  await haShot('ha-integration-camera-removed', '/config/integrations/integration/netvue_bridge');
  await ok(api('POST', '/cameras', { host: GARAGE, stream_name: 'garage', name: 'Garage' }));
  await state(GARAGE, 'live');
  await until('the camera back', async () => (await refresh()).some(e => e.entity_id.startsWith('camera.garage')), 150);
}, true);

// ------------------------------------------------------- Both at the same time
await step('both', 'Both: the same switch changed from each side at once, five times', async () => {
  const light = entity('switch', 'garden', 'status_light');
  for (let round = 0; round < 5; round++) {
    const fromWeb = round % 2 === 0;
    const [, fromHA] = await Promise.all([setting(GARDEN, 'status_light', fromWeb).catch(() => {}), call(fromWeb ? 'switch.turn_off' : 'switch.turn_on', light)]);
    expect(fromHA.status === 200, `Home Assistant: HTTP ${fromHA.status}`);
  }
  // Whichever came last, the camera, the bridge and Home Assistant agree.
  await sleep(8000);
  const reported = (await simulated('garden')).reported.statusLight;
  await applied(GARDEN, 'status_light', reported, 90);
  await haIs(light, reported ? 'on' : 'off', 150);
  return `settled on ${reported}`;
});

await step('both', 'Both: two settings of one camera changed at once, one from each side', async () => {
  const [, fromHA] = await Promise.all([setting(GARDEN, 'flip', true), call('number.set_value', entity('number', 'garden', 'speaker_volume'), { value: 55 })]);
  expect(fromHA.status === 200, `Home Assistant: HTTP ${fromHA.status}`);
  await until('both on the camera', async () => {
    const reported = (await simulated('garden')).reported;
    return reported.flip === true && reported.speakerVolume === 55;
  }, 60);
  await haIs(entity('switch', 'garden', 'flip'), 'on', 150);
  await applied(GARDEN, 'speaker_volume', 55, 90);
  await setting(GARDEN, 'flip', false);
});

await step('both', 'Both: a sleep from Home Assistant while the web page asks a reboot', async () => {
  const sleepSwitch = entity('switch', 'entry', 'sleep');
  const [reboot, asleep] = await Promise.all([api('POST', `/cameras/${ENTRY}/cloud/commands/reboot`), call('switch.turn_on', sleepSwitch)]);
  await sleep(REBOOT + 12000); // past the reboot
  const simulatedEntry = await simulated('entry');
  const want = simulatedEntry.asleep ? 'asleep' : 'live';
  await state(ENTRY, want, 200);
  await haIs(sleepSwitch, simulatedEntry.asleep ? 'on' : 'off', 150);
  await tiles();
  await shot('both-sleep-and-reboot-web');
  await haShot('both-sleep-and-reboot-ha', DASHBOARD);
  await ok(call('switch.turn_off', sleepSwitch));
  await state(ENTRY, 'live', 200);
  return `reboot HTTP ${reboot.status}, sleep HTTP ${asleep.status}; the camera ended ${want}`;
}, true);

await step('both', 'Both: a camera renamed from each side at once', async () => {
  const name = entity('text', 'entry', 'name');
  await Promise.all([setting(ENTRY, 'name', 'Porch').catch(() => {}), call('text.set_value', name, { value: 'Hall' })]);
  await sleep(10000);
  const final = await valueOf(ENTRY, 'name');
  expect(['Porch', 'Hall'].includes(final), `name ${final}`);
  await until('Home Assistant showing the same name', async () => { await haPoll(); return (await haState(name)).state === final; }, 90);
  await setting(ENTRY, 'name', 'Entry');
  return `settled on ${final}`;
}, true);

await step('both', 'Both: a camera removed in the web page while Home Assistant changes it', async () => {
  const flip = entities.find(e => e.entity_id.startsWith('switch.workshop') && e.translation_key === 'flip')
    || entities.find(e => e.entity_id.startsWith('switch.garage') && e.translation_key === 'sleep');
  expect(flip, 'no switch of the camera to remove');
  const host = flip.entity_id.startsWith('switch.workshop') ? WORKSHOP : GARAGE;
  const [removed, changed] = await Promise.all([api('DELETE', `/cameras/${host}`), call('switch.turn_on', flip.entity_id)]);
  expect(removed.status === 200, `removal: HTTP ${removed.status}`);
  await until('its entities gone', async () => !(await refresh()).some(e => e.entity_id === flip.entity_id), 150);
  expect((await http(HA, 'GET', '/api/onboarding')).status === 200, 'Home Assistant no longer answers');
  return `removal HTTP ${removed.status}, change from Home Assistant HTTP ${changed.status}`;
});

await step('both', 'Both: during a cloud outage Home Assistant reports the failure, then everything recovers', async () => {
  const light = entity('switch', 'garden', 'status_light');
  const before = (await haState(light)).state;
  await control('/cloud/down');
  let fromWeb, fromHA;
  try {
    [fromWeb, fromHA] = await Promise.all([
      api('PUT', `/cameras/${GARDEN}/cloud/settings/status_light`, { value: before !== 'on' }),
      call(before === 'on' ? 'switch.turn_off' : 'switch.turn_on', light)]);
    expect(fromWeb.status === 502 && fromHA.status >= 400, `web HTTP ${fromWeb.status}, Home Assistant HTTP ${fromHA.status}`);
    expect((await haState(light)).state === before, 'the switch changed without the cloud');
    expect(stateOf(await camera(GARDEN)) === 'live', 'video stopped with the cloud');
    await haShot('both-cloud-outage-ha', DASHBOARD);
  } finally {
    await control('/cloud/up');
  }
  await ok(call(before === 'on' ? 'switch.turn_off' : 'switch.turn_on', light));
  await haIs(light, before === 'on' ? 'off' : 'on', 150);
  return `web HTTP ${fromWeb.status}, Home Assistant HTTP ${fromHA.status}`;
});

await step('base', 'End: every camera left is live, no page error, no protocol error', async () => {
  if (removedAt) {
    await sleep(Math.max(0, removedAt + 70000 - Date.now()));
    expect(stateOf(await camera(CHALET)) === 'absent', 'the camera removed in Home Assistant was added again by itself');
  }
  const hosts = (await api('GET', '/status')).json.cameras.map(c => c.host);
  for (const host of hosts) await state(host, 'live', 200);
  const cameras = (await http(CONTROL, 'GET', '/status')).json.cameras;
  const protocol = cameras.flatMap(c => (c.protocol_errors || []).map(e => `${c.name}: ${e}`));
  expect(protocol.length === 0, `protocol errors: ${protocol.join('; ')}`);
  expect(pageErrors.length === 0, `page errors: ${pageErrors.join('; ')}`);
  await tiles();
  await shot('web-end');
  if (haTokens) await haShot('ha-end', DASHBOARD);
  return `${hosts.length} cameras live`;
});

await browser.close();
const failed = steps.filter(s => s.result === 'FAIL');
const count = result => steps.filter(s => s.result === result).length;
const lines = [
  `# Bench scenario, bridge ${bridge.version}`, '',
  `Revision ${bridge.revision}; ${steps.length} steps: ${count('ok')} ok, ${count('FAIL')} failed, ${count('absent')} absent from this version` +
  `${QUICK || ONLY.length ? `, ${count('skipped')} skipped` : ''}${QUICK ? ' (quick run)' : ''}${ONLY.length ? ` (ONLY=${ONLY.join(',')})` : ''}; ` +
  `${Math.round(steps.reduce((sum, s) => sum + s.seconds, 0))} s. Synthetic: it proves nothing about real cameras.`, '',
  '| # | Step | Result | Seconds | Images | Note |', '|---|---|---|---|---|---|',
  ...steps.map((s, index) => `| ${index + 1} | ${s.name} | ${s.result} | ${s.seconds} | ${s.images.join(', ')} | ${s.note.replace(/\|/g, '/')} |`),
  '',
];
writeFileSync(`${OUT}/report.md`, lines.join('\n'));
writeFileSync(`${OUT}/report.json`, JSON.stringify({ version: bridge.version, revision: bridge.revision, steps }, null, 1));
console.log(lines.join('\n'));
process.exit(failed.length ? 1 : 0);
