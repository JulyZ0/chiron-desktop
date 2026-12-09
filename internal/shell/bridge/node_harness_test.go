package bridge

// node_harness_test.go 是 TestScriptRunsInNode 用的 JS 侧桩。
//
// 它做的事：把生成的脚本当成 ES module 加载，用 window.wails 桩截住 Call.ByName 与
// Events.On，然后按 preload.cjs 的调用面逐条打一遍 —— 形参个数、入参整形、事件载荷
// 全都来自真实生成的脚本文本，不是另一份手写实现。

const nodeHarness = `
import { pathToFileURL } from 'node:url';

const calls = [];
const listeners = new Map();
const wails = {
  Call: {
    ByName: (...args) => {
      calls.push(args);
      return Promise.resolve('ok');
    },
  },
  Events: {
    On: (name, cb) => {
      const list = listeners.get(name) || [];
      list.push(cb);
      listeners.set(name, list);
      return () => listeners.set(name, (listeners.get(name) || []).filter((x) => x !== cb));
    },
  },
};

globalThis.window = { wails };
await import(pathToFileURL(process.argv[2]).href);

const d = globalThis.window.chironDesktop;
let checks = 0;
const tick = () => new Promise((r) => setTimeout(r, 0));
const emit = (name, data) => {
  for (const cb of listeners.get(name) || []) cb({ name, data });
};

function fail(label, detail) {
  console.error('BRIDGE-FAIL ' + label + ' :: ' + detail);
  process.exit(1);
}
function eq(label, actual, expected) {
  checks++;
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) fail(label, 'got ' + a + ', want ' + e);
}
function last() {
  if (!calls.length) fail('call', '没有产生任何绑定调用');
  return calls[calls.length - 1];
}
function reset() {
  calls.length = 0;
}

// ── 启动常量（preload.cjs 的同步字段） ────────────────────────────────────
eq('platform', d.platform, 'win32');
eq('isDesktop', d.isDesktop, true);
eq('deviceToken', d.deviceToken, 'tok');
eq('titleBar.mode', d.titleBar.mode, 'custom');
eq('versions.electron', d.versions.electron, '');
eq('typeof getAppInfo', typeof d.getAppInfo, 'function');
eq('window.quickAsk 别名', globalThis.window.quickAsk === d.quickAsk, true);

// ── 无参通道：0 个位置参数 ───────────────────────────────────────────────
reset();
await d.getAppInfo();
eq('getAppInfo fqn', last()[0], 'github.com/JulyZ0/chiron-desktop/internal/shell/window.Service.AppInfo');
eq('getAppInfo arity', last().length - 1, 0);

reset();
await d.titleBar.minimize();
eq('titleBar.minimize fqn', last()[0], 'github.com/JulyZ0/chiron-desktop/internal/shell/window.Service.Minimize');
eq('titleBar.minimize arity', last().length - 1, 0);

reset();
await d.browserView.status();
eq('browserView.status arity', last().length - 1, 0);

// ── 单参通道：个数必须给满，undefined 折成 null ──────────────────────────
reset();
await d.copyText('hello');
eq('copyText args', last().slice(1), ['hello']);

reset();
await d.copyText();
eq('copyText 缺参 → null', last().slice(1), [null]);

reset();
await d.saveToken();
eq('saveToken 缺参 arity', last().length - 1, 1);

// ── preload 做过归一化的四条 ─────────────────────────────────────────────
reset();
await d.setGlobalShortcut();
eq('setGlobalShortcut 空', last().slice(1), [{ binding: null }]);

reset();
await d.setGlobalShortcut('CommandOrControl+Shift+Space');
eq('setGlobalShortcut 字符串', last().slice(1), [{ binding: 'CommandOrControl+Shift+Space' }]);

reset();
await d.setTrayUnread(-3);
eq('setTrayUnread 负数归零', last().slice(1), [{ count: 0 }]);

reset();
await d.setTrayUnread(7);
eq('setTrayUnread 数值', last().slice(1), [{ count: 7 }]);

reset();
await d.setTrayUnread();
eq('setTrayUnread 缺参', last().slice(1), [{ count: 0 }]);

reset();
await d.verifyLockPassword('pw');
eq('verifyLockPassword 字符串', last().slice(1), [{ password: 'pw', token: '' }]);

reset();
await d.verifyLockPassword({ password: 'p', token: '123456' });
eq('verifyLockPassword 对象', last().slice(1), [{ password: 'p', token: '123456' }]);

reset();
await d.quickAsk.submit('hi');
eq('quickAsk.submit', last().slice(1), [{ text: 'hi' }]);

// ── 双参通道 ─────────────────────────────────────────────────────────────
reset();
await d.setMode('cloud', { deleteLocalData: true });
eq('setMode args', last().slice(1), ['cloud', { deleteLocalData: true }]);

reset();
await d.setApiUrl('http://127.0.0.1:8080');
eq('setApiUrl 缺第二参 → null', last().slice(1), ['http://127.0.0.1:8080', null]);

// ── 事件：名字、载荷整形、取消订阅 ───────────────────────────────────────
const autoLock = [];
const offAutoLock = d.onAutoLock((payload) => autoLock.push(payload));
await tick();
emit('desktop:auto-lock', null);
emit('desktop:auto-lock', { reason: 'suspend' });
eq('onAutoLock 整形', autoLock, [{}, { reason: 'suspend' }]);
offAutoLock();
emit('desktop:auto-lock', { reason: 'lock-screen' });
eq('onAutoLock 取消订阅后不再回调', autoLock.length, 2);

const texts = [];
const offText = d.onQuickAskText((text) => texts.push(text));
await tick();
emit('desktop:quick-ask-text', { text: '' });
emit('desktop:quick-ask-text', null);
emit('desktop:quick-ask-text', { text: '你好' });
eq('onQuickAskText 空串不回调', texts, ['你好']);
offText();

const states = [];
d.titleBar.onStateChange((state) => states.push(state));
await tick();
emit('desktop:window-state', { maximized: true, fullScreen: false, focused: true });
eq('onStateChange 载荷', states, [{ maximized: true, fullScreen: false, focused: true }]);

let quickAskHits = 0;
d.onQuickAsk(() => { quickAskHits++; });
await tick();
emit('desktop:quick-ask', null);
eq('onQuickAsk 无参回调', quickAskHits, 1);

const stages = [];
d.onRuntimeInstallStage((info) => stages.push(info));
await tick();
emit('desktop:runtime-stage', { stage: 'download', percent: 42 });
eq('onRuntimeInstallStage 载荷', stages, [{ stage: 'download', percent: 42 }]);

if (!listeners.has('desktop:engine-crash')) {
  d.onEngineCrash(() => {});
  await tick();
}
eq('事件名与通道同名', [...listeners.keys()].sort(), [
  'desktop:auto-lock',
  'desktop:engine-crash',
  'desktop:quick-ask',
  'desktop:quick-ask-text',
  'desktop:runtime-stage',
  'desktop:window-state',
]);

console.log('BRIDGE-OK ' + checks + ' checks');
`
