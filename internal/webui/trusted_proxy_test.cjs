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
  section('async function adminRequest(', 'function reauthenticate('),
  section('function trustedProxyView(', 'function auditView('),
  section('const adminActs=', 'function changePolicySelection('),
  section("document.addEventListener('submit',", "$('#authHelpDialog').addEventListener('click'"),
].join('\n');

function harness(admin = true) {
  const calls = [], errors = [], messages = [], listeners = {};
  let modal = null, confirmation = null, reauth = 0, closed = 0, reloads = 0;
  const proxy = {id:'proxy-one', name:'Storage', address:'192.0.2.10', enabled:true};
  const esc = value => String(value??'').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const ctx = vm.createContext({
    console, modalState:null,
    db:{trustedProxies:[proxy], proxyPolicy:{loopbackMode:'auto'}, settings:{reauth:false}},
    app:{revision:7}, state:{},
    isAdmin:()=>admin,
    document:{addEventListener:(type, fn)=>{listeners[type]=fn;}},
    esc, badge:(text, color='')=>`<b class="${color}">${text}</b>`, icon:()=>'',
    head:text=>`<h2>${text}</h2>`, button:label=>`<button>${label}</button>`,
    ib:(label,act,_icon,extra)=>`<button data-act="${act}" ${extra}>${label}</button>`,
    notice:text=>`<aside>${text}</aside>`, setting:(title,text,control)=>`<p>${title}${text}${control}</p>`,
    modalFooter:()=>'',
    openModal:(title,_kicker,body,_footer,kind,data)=>{modal={title,body};ctx.modalState={kind,revision:ctx.app.revision,...data};},
    closeModal:()=>{closed++;ctx.modalState=null;},
    ask:(title,text,yes,fn,detail)=>{confirmation={title,text,yes,fn,detail};},
    handleError:error=>errors.push(error), toast:message=>messages.push(message),
    refresh:async()=>{}, render:()=>{},
    loadState:async()=>{reloads++;ctx.app.revision=12;},
    request:async(path,body)=>{calls.push({path,body});return {ok:true,revision:8};},
    reauthenticate:async()=>{reauth++;},
    FormData:class {
      constructor(form){this.values=form.values;}
      get(key){return this.values[key]??null;}
      has(key){return Object.hasOwn(this.values,key);}
    },
  });
  vm.runInContext(source,ctx);
  return {ctx,calls,errors,messages,listeners,proxy,modal:()=>modal,confirmation:()=>confirmation,
    reauth:()=>reauth,closed:()=>closed,reloads:()=>reloads,
    async submit(values={}) {
      const button={disabled:false};
      const form={id:'modalForm',dataset:{},querySelectorAll:()=>[button],values:{name:'Storage',address:'192.0.2.10',...values}};
      await listeners.submit({preventDefault(){},target:form});
      return {form,button};
    },
    async click(act,id) {
      const button={disabled:false,dataset:{act,id}};
      await listeners.click({target:{closest:selector=>selector==='[data-act]'?button:null}});
    },
  };
}

test('empty policy displays only the built-in loopback row and the actual server mode',()=>{
  const h=harness();h.ctx.db.trustedProxies=[];
  for(const [mode,label] of [['auto','기본 정책'],['legacy','레거시 정책'],['disabled','서버에서 비활성화']]){
    h.ctx.db.proxyPolicy.loopbackMode=mode;
    const view=h.ctx.trustedProxyView();
    assert.match(view,/등록된 원격 프록시가 없습니다\./);
    assert.match(view,/127\.0\.0\.0\/8 · ::1/);
    assert.ok(view.includes(label));
    assert.equal((view.match(/<tbody><tr>/g)||[]).length,1);
    assert.doesNotMatch(view,/data-act="(?:edit|delete)-proxy"/);
    assert.doesNotMatch(view,/192\.0\.2\.10|스토리지 서버/);
    if(mode==='disabled')assert.doesNotMatch(view,/>허용</);
  }
});

test('server-provided proxy fields are escaped and labels are excluded from translation',()=>{
  const h=harness();
  Object.assign(h.proxy,{name:'<img src=x onerror=alert(1)>',address:'"><script>bad()</script>',id:'" onclick="bad()'});
  const view=h.ctx.trustedProxyView();
  assert.doesNotMatch(view,/<img|<script>| onclick="bad/);
  assert.match(view,/translate="no">&lt;img/);
  assert.match(view,/data-id="&quot; onclick=&quot;bad\(\)"/);
  h.ctx.trustedProxyModal(h.proxy.id);
  assert.match(h.modal().body,/value="&lt;img/);
  assert.doesNotMatch(h.modal().body,/<img|<script>/);
});

test('create and edit submit real API fields with the editor revision, preserving disabled state',async()=>{
  for(const existing of [false,true]){
    const h=harness();h.proxy.enabled=false;
    h.ctx.trustedProxyModal(existing?h.proxy.id:undefined);
    h.ctx.app.revision=99;
    await h.submit({name:'  Storage renamed  ',address:'  2001:db8::10  '});
    assert.equal(h.calls.length,1);
    const call=h.calls[0];
    assert.equal(call.path,'/api/access/admin');
    assert.equal(call.body.action,'proxy.upsert');
    assert.equal(call.body.revision,7);
    assert.equal(call.body.proxy.id,existing?'proxy-one':'');
    assert.equal(call.body.proxy.name,'Storage renamed');
    assert.equal(call.body.proxy.address,'2001:db8::10');
    assert.equal(call.body.proxy.enabled,false);
    assert.equal(h.closed(),1);
  }
});

test('disabling or replacing an enabled address requires confirmation before the mutation',async()=>{
  for(const change of [{},{address:'192.0.2.11',enabled:'on'}]){
    const h=harness();h.ctx.trustedProxyModal(h.proxy.id);
    await h.submit(change);
    assert.equal(h.calls.length,0);
    assert.match(h.confirmation().text,/원격 로그인이 제한/);
    assert.match(h.confirmation().detail,/Storage/);
    assert.match(h.confirmation().detail,/192\.0\.2\.(10|11)/);
    assert.equal(h.closed(),0); // Canceling confirmation leaves the editor intact.
    h.ctx.app.revision=99;
    await h.confirmation().fn();
    assert.equal(h.calls.length,1);
    assert.equal(h.calls[0].body.revision,7);
    assert.equal(h.closed(),1);
  }
});

test('deletion identifies the target and retains its reviewed revision',async()=>{
  const h=harness();await h.click('delete-proxy',h.proxy.id);
  assert.equal(h.calls.length,0);
  assert.match(h.confirmation().detail,/Storage/);
  assert.match(h.confirmation().detail,/192\.0\.2\.10/);
  h.ctx.app.revision=42;
  await h.confirmation().fn();
  assert.equal(h.calls[0].body.action,'proxy.delete');
  assert.equal(h.calls[0].body.id,'proxy-one');
  assert.equal(h.calls[0].body.revision,7);
});

test('proxy changes honor server-required reauthentication even with the general toggle disabled',async()=>{
  const h=harness();h.ctx.trustedProxyModal();
  const calls=[];h.ctx.request=async(path,body)=>{
    calls.push({path,body});
    if(calls.length===1)throw {code:'reauth_required',status:403};
    return {ok:true};
  };
  await h.submit({enabled:'on'});
  assert.equal(h.reauth(),1);
  assert.equal(calls.length,2);
  assert.equal(calls[0].body,calls[1].body);
  assert.equal(calls[1].body.proxy.enabled,true);
  assert.equal(h.closed(),1);
});

test('validation errors and canceled reauthentication preserve the editor and its inputs',async()=>{
  for(const cancel of [false,true]){
    const h=harness();h.ctx.trustedProxyModal();const editor=h.ctx.modalState;
    h.ctx.request=async()=>{throw {code:cancel?'reauth_required':'Bad Request',status:cancel?403:400,message:'Invalid proxy'};};
    if(cancel)h.ctx.reauthenticate=async()=>{throw new Error('Canceled');};
    const {form,button}=await h.submit({name:'Pending value',address:'invalid',enabled:'on'});
    assert.equal(h.ctx.modalState,editor);
    assert.equal(form.values.name,'Pending value');
    assert.equal(form.values.address,'invalid');
    assert.equal(form.dataset.busy,'0');assert.equal(button.disabled,false);
    assert.equal(h.closed(),0);assert.equal(h.messages.length,0);assert.equal(h.errors.length,1);
  }
});

test('conflicts reload the list but never overwrite or silently retry a stale editor',async()=>{
  const h=harness();h.ctx.trustedProxyModal();const editor=h.ctx.modalState;
  let requests=0;h.ctx.request=async()=>{requests++;throw {status:409,message:'Conflict'};};
  await h.submit({enabled:'on'});
  assert.equal(requests,1);assert.equal(h.reloads(),1);
  assert.equal(h.ctx.modalState,editor);assert.equal(editor.revision,7);
  assert.equal(h.ctx.app.revision,12);assert.equal(h.closed(),0);
  assert.match(h.errors[0].message,/창을 닫고 최신 목록에서 다시 열어/);
});

test('a confirmed change still reports success when removing current trust blocks the refresh',async()=>{
  const h=harness();h.ctx.trustedProxyModal();
  h.ctx.refresh=async()=>{throw {status:401,message:'Authentication required'};};
  await h.submit({enabled:'on'});
  assert.equal(h.calls.length,1);assert.equal(h.closed(),1);
  assert.equal(h.errors[0].status,401);
  assert.deepEqual(h.messages,['프록시 설정을 저장했습니다.']);
});

test('non-admin users cannot open proxy editors or initiate proxy mutations',async()=>{
  const h=harness(false);
  assert.equal(h.ctx.trustedProxyView(),'');
  for(const action of ['add-proxy','edit-proxy','delete-proxy'])await h.click(action,h.proxy.id);
  h.ctx.trustedProxyModal(h.proxy.id);h.ctx.deleteTrustedProxy(h.proxy.id);
  assert.equal(h.modal(),null);assert.equal(h.confirmation(),null);assert.equal(h.calls.length,0);
});

test('proxy labels and server validation errors have English and Japanese translations',()=>{
  const c=vm.createContext({});vm.runInContext(section('const I18N = {','let locale='),c);
  const strings=['신뢰 프록시','프록시 추가','프록시 편집','프록시 삭제','프록시 신뢰 활성화','프록시 목록이 변경되었습니다. 창을 닫고 최신 목록에서 다시 열어 주세요.','이미 등록된 프록시 주소입니다','모든 주소를 신뢰하는 /0 범위는 사용할 수 없습니다'];
  for(const key of strings){
    const translations=vm.runInContext(`I18N[${JSON.stringify(key)}]`,c);
    assert.equal(translations.length,2);assert.ok(translations.every(v=>typeof v==='string'&&v.length));
  }
});
