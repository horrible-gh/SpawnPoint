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
  section('const current=()=>', 'function toast('),
  section('function impactRestrictions(', 'async function policyImpact('),
  section('function processAccessPreview(', 'function setting('),
  section('function syncProcessDelegationNotice(', '// Keep the editor (including unsaved fields)'),
  section('async function reviewProcessGroup(', 'function envRow('),
  section("document.addEventListener('change',", "document.addEventListener('submit',"),
  section("document.addEventListener('submit',", "$('#authHelpDialog').addEventListener('click'"),
].join('\n');

function harness(actor = 'admin') {
  const listeners = {}, calls = [], errors = [], elements = {};
  let modal = null, saved = 0, reauth = 0;
  const process = {id:'p', name:'FlowGate', pg:'g', cmd:'original command', cwd:'/srv', env:{MODE:'test'}, account:'flowgate', protected:false, auto:false, overrides:{}, capabilities:{view:true,run:true,edit:true}};
  const roles = Object.fromEntries(['admin','manager','developer','reference','viewer'].map(role => [role, {label:role, cap:role==='viewer'?1:3}]));
  const esc = value => String(value).replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;').replaceAll('"','&quot;');
  const ctx = vm.createContext({
    console, roles, modalState:null,
    db:{users:Object.keys(roles).map(id=>({id, name:id, role:id, groups:['dev'], status:'active'})), userGroups:[{id:'dev',name:'Developers'}], processGroups:[{id:'g',name:'Test',rules:{'g:dev':{level:3}},can_create:true}], processes:[process], settings:{}},
    state:{actor, os:'linux', policyGroup:'g', policyTarget:'group', effectiveUser:'developer', policyDraft:{'g:dev':{level:3}}, policyDirty:true},
    app:{revision:7},
    document:{addEventListener:(type, fn)=>{listeners[type]=fn;}},
    $:selector=>elements[selector],
    $$:()=>[],
    esc, badge:(value)=>`<b>${value}</b>`, icon:()=>'',
    notice:value=>`<aside>${value}</aside>`,
    button:label=>`<button>${label}</button>`,
    setting:(label,_help,control)=>`<label>${label}${control}</label>`,
    switchControl:(name,checked)=>`<input name="${name}" type="checkbox" ${checked?'checked':''}>`,
    option:(value,label)=>`<option value="${value}">${label}</option>`,
    pathForOS:value=>value, accountForOS:value=>value, commandForOS:value=>value,
    envRow:(key,value)=>`<input name="envKey" value="${key}"><input name="envValue" value="${value}">`,
    toast:message=>errors.push(message), handleError:error=>errors.push(error),
    openModal:(title,_eyebrow,body,_foot,kind,data)=>{
      modal={title,body,kind};ctx.modalState={kind,revision:7,...data};
      elements['#modalForm [name="protected"]']=/name="protected"[^>]*checked/.test(body)?{checked:true}:{checked:false};
      elements['#executionDelegationWarning']=body.includes('id="executionDelegationWarning"')?{hidden:true}:undefined;
      elements['#editorIdentity']={hidden:!ctx.modalState.specific};
    },
    modalFooter:()=>'', ensureDraft:()=>{}, localizeAll:()=>{},
    draftDatabase:()=>JSON.parse(JSON.stringify(ctx.db)),
    permissionRuleCard:()=>'', pageTitle:()=>'', head:title=>`<h2>${title}</h2>`, ib:()=>'', roleBadge:()=>'', capabilityGrid:()=>'',
    request:async(path,body,method)=>{calls.push({path,body,method});return {process:{id:'p'},persisted:true};},
    saved:async()=>{saved++;}, reauthenticate:async()=>{reauth++;},
    FormData:class {
      constructor(form){this.values=form.values;}
      get(key){return this.values[key]??null;}
      getAll(key){const value=this.values[key];return value===undefined?[]:Array.isArray(value)?value:[value];}
      has(key){return Object.hasOwn(this.values,key);}
    },
  });
  vm.runInContext(source,ctx);
  return {ctx, calls, errors, elements, process, listeners, modal:()=>modal, saves:()=>saved, reauth:()=>reauth,
    async submit(values={}, mode='save'){
      const form={id:'modalForm',dataset:{},querySelectorAll:()=>[],values:{name:'Updated',cmd:'updated command',cwd:'/srv/new',pg:'g',envKey:['MODE'],envValue:['changed'],...values}};
      await listeners.submit({preventDefault(){},target:form,submitter:{value:mode}});
      return form;
    },
  };
}

test('delegated editors can edit command settings while the execution identity stays read-only', async()=>{
  const h=harness('developer');h.ctx.processEditor('p');
  assert.match(h.modal().body,/<input id="executionUser"[^>]*readonly[^>]*value="flowgate"/);
  assert.doesNotMatch(h.modal().body,/id="executionPassword"|name="protected"/);
  assert.match(h.modal().body,/<textarea id="processCommand"[^>]*>original command/);
  assert.match(h.modal().body,/<select name="pg"[^>]*disabled/);
  await h.submit({account:'different-user',executionPassword:'must-not-be-sent',protected:'on'});
  const saved=h.calls[0];
  assert.equal(saved.method,'PUT');
  assert.equal(saved.body.cmd,'updated command');
  assert.equal(saved.body.env.MODE,'changed');
  assert.equal(saved.body.group_id,'g');
  assert.equal(Object.hasOwn(saved.body,'run_as'),false);
  assert.equal(Object.hasOwn(saved.body,'protected'),false);
});

test('new execution identities start protected and warn on explicit delegation',()=>{
  const h=harness();h.ctx.processEditor();
  const protection=h.elements['#modalForm [name="protected"]'];
  const warning=h.elements['#executionDelegationWarning'];
  assert.equal(protection.checked,false);assert.equal(warning.hidden,true);
  h.ctx.setProcessExecutionMode(true);
  assert.equal(protection.checked,true);assert.equal(warning.hidden,true);
  protection.checked=false;
  h.listeners.change({target:{name:'protected',id:'',dataset:{},closest:()=>true}});
  assert.equal(warning.hidden,false);
  assert.match(h.modal().body,/편집 권한을 받은 사용자는 이 OS 계정으로 실행할 명령을 바꿀 수 있습니다\./);
  h.ctx.setProcessExecutionMode(false);assert.equal(warning.hidden,true);
  h.ctx.setProcessExecutionMode(true);
  assert.equal(protection.checked,false);assert.equal(warning.hidden,false);
});

test('reopening an already delegated process preserves the explicit protection choice',()=>{
  const h=harness();h.ctx.processEditor('p');
  assert.equal(h.elements['#modalForm [name="protected"]'].checked,false);
  assert.equal(h.elements['#executionDelegationWarning'].hidden,false);
  h.ctx.setProcessExecutionMode(false);h.ctx.setProcessExecutionMode(true);
  assert.equal(h.elements['#modalForm [name="protected"]'].checked,false);
});

test('rejected save or canceled reauthentication keeps the editor and its pending inputs',async()=>{
  for(const canceled of [false,true]){
    const h=harness();h.ctx.processEditor('p');const original=h.ctx.modalState;
    h.ctx.request=async()=>{throw Object.assign(new Error('rejected'),{code:canceled?'reauth_required':'forbidden'});};
    if(canceled)h.ctx.reauthenticate=async()=>{throw new Error('canceled');};
    const form=await h.submit({account:'flowgate'});
    assert.equal(h.saves(),0);assert.equal(h.ctx.modalState,original);
    assert.equal(form.values.cmd,'updated command');assert.equal(form.dataset.busy,'0');
    assert.equal(h.errors.length,1);
  }
});

test('protection changes retry after reauthentication with the same input and HTTP method',async()=>{
  for(const existing of [false,true]){
    const h=harness();h.ctx.processEditor(existing?'p':undefined);h.ctx.setProcessExecutionMode(true);
    const calls=[];h.ctx.request=async(path,body,method)=>{
      calls.push({path,body,method});
      if(calls.length===1)throw {code:'reauth_required'};
      return {process:{id:'p'},persisted:true};
    };
    await h.submit({account:'flowgate'});
    assert.equal(h.reauth(),1);assert.equal(h.saves(),1);
    assert.equal(calls[0].body,calls[1].body);
    assert.equal(calls[1].method,existing?'PUT':'POST');
    assert.equal(calls[1].body.protected,false);
  }
});

test('group preview distinguishes defaults from each process final permission',()=>{
  const h=harness();
  h.process.protected=true;
  h.ctx.db.processes.push({...h.process,id:'open',name:'Delegated',protected:false});
  const markup=h.ctx.permissionsView();
  assert.match(markup,/그룹 기본 권한 미리보기/);
  assert.match(markup,/그룹 기본 허용/);
  assert.match(markup,/프로세스별 실제 권한/);
  const rows=[...markup.matchAll(/<div class="process-access-row">([\s\S]*?)<\/div><\/div>/g)].map(match=>match[1]);
  assert.equal(rows.length,2);
  assert.match(rows[0],/FlowGate/);assert.match(rows[0],/<b>실행<\/b>/);assert.match(rows[0],/편집·삭제 보호/);
  assert.match(rows[1],/Delegated/);assert.match(rows[1],/<b>편집·실행<\/b>/);assert.doesNotMatch(rows[1],/편집·삭제 보호/);
});

test('moving and unprotecting preview the final protection state before saving',async()=>{
  const h=harness();h.process.protected=true;h.ctx.processEditor('p');
  h.ctx.db.processGroups.push({id:'new',name:'New group',rules:{}});
  const requests=[];
  h.ctx.adminRequest=async(body)=>{
    requests.push(body);
    return {revision:8,impact:{gained:1,lost:0,rows:[{user:'developer',process:'FlowGate',gained:'편집',lost:''}]}};
  };
  h.elements['#processMoveDialog']={showModal(){},close(){},innerHTML:''};
  h.elements['#processMoveCancel']={focus(){}};
  h.elements['#processMoveApply']={};
  const pending=h.submit({pg:'new'});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(requests[0].destination,'new');
  assert.equal(requests[0].protected,false);
  assert.match(h.elements['#processMoveDialog'].innerHTML,/편집/);
  assert.equal(h.calls.length,0);
  h.elements['#processMoveApply'].onclick();
  await pending;
  assert.equal(h.calls[0].body.group_id,'new');
  assert.equal(h.calls[0].body.protected,false);
  assert.equal(h.calls[0].body.revision,8);
});

test('no-change server preview explains blocked grants and escapes server labels',async()=>{
  const h=harness();
  h.ctx.adminRequest=async()=>({revision:9,impact:{gained:0,lost:0,rows:[],blocked:[{user:'<user>',process:'FlowGate',reason:'편집·삭제 보호'}],blocked_truncated:true}});
  await h.ctx.serverImpact({action:'policy',revision:7});
  assert.match(h.modal().body,/접근 권한 변화 없음/);
  assert.match(h.modal().body,/권한 적용 제한/);
  assert.match(h.modal().body,/편집·삭제 보호/);
  assert.match(h.modal().body,/&lt;user&gt;/);
  assert.match(h.modal().body,/처음 500개 제한/);
  assert.equal(h.ctx.modalState.request.revision,9);
});

test('delegation warning and restriction labels have English and Japanese translations',()=>{
  const dict=section('const I18N = {','let locale=');
  const c=vm.createContext({});vm.runInContext(dict,c);
  for(const key of ['편집 권한을 받은 사용자는 이 OS 계정으로 실행할 명령을 바꿀 수 있습니다.','그룹 기본 권한 미리보기','프로세스별 실제 권한','권한 적용 제한','편집·삭제 보호']){
    const values=vm.runInContext(`I18N[${JSON.stringify(key)}]`,c);
    assert.equal(values.length,2);assert.ok(values.every(value=>typeof value==='string'&&value.length));
  }
});
