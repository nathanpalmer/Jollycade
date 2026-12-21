// Run with Node.js. Exercise the actual browser key handler without a DOM.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = fs.readFileSync(path.join(__dirname, 'ui', 'app.js'), 'utf8');
new vm.Script(source); // Also validate the complete UI script's syntax.
const start = source.indexOf("window.addEventListener('keydown', e => {");
const end = source.indexOf('// The browser engine', start);
assert(start >= 0 && end > start);
const calls = [], actions = [];
let handler, prevented = 0;
const context = {
  window: { addEventListener: (type, fn) => { assert.equal(type, 'keydown'); handler = fn; } },
  S: { session: { emu: 'retroarch' }, stack: [] },
  menuOv: null, menuInputReadyAt: 0, performance: { now: () => 10000 },
  api: (route, args) => { calls.push([route, args.cmd]); return Promise.resolve({ ok: true }); },
  toast: () => assert.fail('unexpected error'),
  saver: false, armIdle: () => {}, KEYS: { Escape: 'back', Enter: 'ok' },
  document: { body: { classList: { remove: () => {} } } },
  act: action => actions.push(action),
};
vm.runInNewContext(source.slice(start, end), context);
const escape = repeat => handler({ key: 'Escape', repeat, preventDefault: () => prevented++ });
escape(false); // The keyboard half of Exit arrives before the Guide menu event.
context.menuOv = {}; context.S.stack = [{ name: 'menu', onBack: () => assert.fail('Exit resumed game') }];
escape(false); // The same signal after the menu is open must stay idempotent.
escape(true); // Holding Exit must not create repeat commands.
assert.deepEqual(calls, [['session', 'menu'], ['session', 'menu']]);
assert.deepEqual(actions, []);
assert.equal(prevented, 3);
context.S.session = null; context.menuOv = null; context.S.stack = [];
escape(false); // Ordinary navigation keeps Escape's Back behavior.
assert.deepEqual(actions, ['back']);
console.log('PASS: Exit before/after Guide opens menu, repeats ignored, no Resume, ordinary Escape still navigates Back');
