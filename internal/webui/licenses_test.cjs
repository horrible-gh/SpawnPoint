'use strict';
const assert = require('node:assert/strict');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');
const {test} = require('node:test');
const vm = require('node:vm');

const html = readFileSync(join(__dirname, 'access.html'), 'utf8');
function section(start, end) {
  const from = html.indexOf(start), to = html.indexOf(end, from + start.length);
  assert.ok(from >= 0 && to > from, `Missing UI section: ${start}`);
  return html.slice(from, to);
}
const source = [
  section('const esc=', 'const clone='),
  section('const icon=', 'const badge='),
  section('const button=', 'const roles='),
  section('function render(preserveLog', 'function brand('),
  section('let licenseEntries=', 'function setupPage('),
  section("$('#licensesDialog').addEventListener('close'", "$('#modal').addEventListener('cancel'"),
].join('\n');

const users = {
  viewer:{id:'viewer', name:'Viewer', role:'viewer', status:'active'},
  admin:{id:'admin', name:'Admin', role:'admin', status:'active'},
};

function harness(user = users.viewer) {
  const listeners = {}, requests = [];
  let body = null, focused = 0;
  const root = {innerHTML:''};
  const text = {innerHTML:'', scrollTop:0};
  const items = [];
  const dialog = {
    open:false, markup:'',
    set innerHTML(value){this.markup=value;body={innerHTML:''};},
    querySelector(selector){assert.equal(selector,'.dialog-body');return body;},
    addEventListener(type, fn){listeners[type]=fn;},
    showModal(){this.open=true;},
    close(){this.open=false;listeners.close();},
  };
  const elements = {
    '#root':root, '#licensesDialog':dialog, '#licensesDialog .lic-text':text,
    '#root [data-act="licenses"]':{focus(){focused++;}},
  };
  const ctx = vm.createContext({
    icons:{}, roles:{viewer:{label:'뷰어'}, admin:{label:'관리자'}},
    $:selector=>elements[selector]??null, $$:()=>items,
    state:{route:'/processes', os:'linux'}, app:{runtime:{server:'server-01'}}, connection:{offline:false},
    current:()=>user, isAdmin:()=>user?.role==='admin', userIdentity:u=>u.id,
    brand:()=>'', nav:(_route,label)=>`<button>${label}</button>`, view:()=>'', renderRail:()=>{},
    renderLogin:()=>'<main>login</main>', languageSelect:()=>'', connectionMarkup:()=>'',
    localizeAll:()=>{}, window:{scrollX:0, scrollY:0, scrollTo(){}},
    request:async path=>{requests.push(path);return {ok:true, entries:[
      {name:'example.com/one', version:'v1.2.3', license:'MIT', files:[{name:'LICENSE', text:'First text'}, {name:'NOTICE', text:'Second text'}]},
      {name:'<img src=x onerror=alert(1)>', version:'', license:'"><script>bad()</script>', files:[{name:'<b>LICENSE</b>', text:'</pre><script>bad()</script>'}]},
    ]};},
  });
  vm.runInContext(source, ctx);
  return {ctx, root, dialog, text, items, requests, body:()=>body, focused:()=>focused, signOut(){user=null;}};
}

test('every signed-in user has the button in the sidebar footer, outside the administrator menu', () => {
  for (const user of [users.viewer, users.admin]) {
    const h = harness(user);
    h.ctx.render();
    assert.equal(h.root.innerHTML.split('data-act="licenses"').length, 2);
    assert.ok(h.root.innerHTML.indexOf('data-act="licenses"') > h.root.innerHTML.indexOf('class="sidebar-footer"'));
    assert.ok(h.root.innerHTML.indexOf('data-act="licenses"') < h.root.innerHTML.indexOf('</aside>'));
  }
});

test('signed-out views have no button and close an open dialog', async () => {
  for (const route of ['/processes', '/login']) {
    const h = harness();
    await h.ctx.openLicenses();
    assert.equal(h.dialog.open, true);
    h.signOut();
    h.ctx.state.route = route;
    h.ctx.render();
    assert.ok(h.root.innerHTML.length > 0);
    assert.doesNotMatch(h.root.innerHTML, /data-act="licenses"|오픈소스 라이선스/);
    assert.equal(h.dialog.open, false);
  }
});

test('the dialog stays open while the page is rendered again and returns focus when closed', async () => {
  assert.ok(html.indexOf('<dialog id="licensesDialog"') > html.indexOf('<div id="root"></div>'));
  const h = harness();
  await h.ctx.openLicenses();
  h.ctx.render(true);
  assert.equal(h.dialog.open, true);
  h.ctx.closeLicenses();
  assert.equal(h.dialog.open, false);
  assert.equal(h.focused(), 1);
});

test('the list is requested once and shows the name, version, license and every file', async () => {
  const h = harness();
  await h.ctx.openLicenses();
  for (const value of ['example.com/one', 'v1.2.3', 'MIT', 'LICENSE', 'First text', 'NOTICE', 'Second text']) {
    assert.ok(h.body().innerHTML.includes(value), value);
  }
  assert.match(h.dialog.markup, /href="\/licenses\?download=1"/);
  h.ctx.closeLicenses();
  await h.ctx.openLicenses();
  assert.deepEqual(h.requests, ['/licenses']);
  assert.ok(h.dialog.markup.includes('First text'));
});

test('names, licenses and texts are escaped and excluded from translation', async () => {
  const h = harness();
  await h.ctx.openLicenses();
  h.text.scrollTop = 40;
  h.ctx.selectLicense(1);
  assert.equal(h.text.scrollTop, 0);
  for (const markup of [h.body().innerHTML, h.text.innerHTML]) assert.doesNotMatch(markup, /<img|<script|<b>/);
  assert.ok(h.body().innerHTML.includes('&lt;img src=x'));
  assert.ok(h.text.innerHTML.includes('&lt;/pre&gt;&lt;script&gt;'));
  assert.match(h.body().innerHTML, /^<div class="lic" translate="no">/);
});

test('a failed request shows only a short error and is retried on the next opening', async () => {
  const h = harness(), request = h.ctx.request;
  h.ctx.request = async () => {throw new Error('internal detail');};
  await h.ctx.openLicenses();
  assert.match(h.body().innerHTML, /role="alert">라이선스를 불러오지 못했습니다\.</);
  assert.doesNotMatch(h.body().innerHTML, /internal detail/);
  h.ctx.closeLicenses();
  h.ctx.request = request;
  await h.ctx.openLicenses();
  assert.ok(h.body().innerHTML.includes('example.com/one'));
});

test('the button and dialog labels have English and Japanese translations', () => {
  const c = vm.createContext({});
  vm.runInContext(section('const I18N = {', 'const I18N_CODES='), c);
  for (const key of ['오픈소스 라이선스', '전체 내려받기', '닫기', '라이선스를 불러오지 못했습니다.']) {
    const translations = vm.runInContext(`I18N[${JSON.stringify(key)}]`, c);
    assert.equal(translations?.length, 2, key);
    assert.ok(translations.every(v => typeof v === 'string' && v.length && !/[가-힣]/.test(v)), key);
  }
  assert.match(section('function localizeAll(){', 'function setLocale('), /getElementById\('licensesDialog'\)/);
});
