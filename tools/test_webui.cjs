// Run the Windows WebUI in an isolated directory. Requires Edge, Node 22+, Python and PyYAML.
// node tools/test_webui.cjs path/to/stratumproxy.exe [expected-version expected-UTC-time [screenshots-dir [--overview|--primary-ui|--certificates]]]
// node tools/test_webui.cjs path/to/stratumproxy.exe --share-forms
// node tools/test_webui.cjs path/to/stratumproxy.exe version UTC-time screenshots-dir --style-audit
const assert = require('node:assert/strict');
const { createHash } = require('node:crypto');
const { spawn, execFileSync } = require('node:child_process');
const { once } = require('node:events');
const fs = require('node:fs');
const net = require('node:net');
const os = require('node:os');
const path = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');

async function until(check, label) {
    const end = Date.now() + 15000;
    do { const value = await check(); if (value) return value; await delay(35); } while (Date.now() < end);
    throw Error('Timed out: ' + label);
}

async function run() {
    const shareForms = process.argv.at(-1) === '--share-forms';
    const classic = process.argv[2] === '--classic-ui'; // loopback WebUI provided by TestClassicUIBrowser
    const [binary = 'stratumproxy.exe', version, built, screenshots] = classic ? [null,null,null,process.argv[4]] : process.argv.slice(2, shareForms ? -1 : undefined);
    const executable = classic ? null : fs.realpathSync(binary);
    const tempBase = path.join(os.tmpdir(), 'opencode');
    const dir = fs.mkdtempSync(path.join(fs.existsSync(tempBase) ? tempBase : os.tmpdir(), 'stratum-ui-'));
    const file = path.join(dir, 'fixture.yml');
    const oldPass = 'fixture-original', newPass = 'fixture-replacement';
    let server, edge, ws;
    const running = p => p && p.exitCode === null && p.signalCode === null;
    try {
        let base = process.argv[3];
        if (!classic) {
            const probe = net.createServer().listen(0, '127.0.0.1'); await once(probe, 'listening');
            base = `http://127.0.0.1:${probe.address().port}`; await new Promise(resolve => probe.close(resolve));
        }
        assert.match(base,/^http:\/\/127\.0\.0\.1:\d+$/);
        const certMode = process.argv[6]==='--certificates';
        if (!classic) fs.writeFileSync(file, `webui:\n  bind: '${new URL(base).host}'\n  auth: {username: tester, passwd: ${oldPass}}\npools:`+(certMode || shareForms?' []\n':`
  - name: Legacy
    coin: moneroocean
    upstream: {address: '127.0.0.1:28001'}
    connection: {bind: '127.0.0.1:0'}
  - name: Aliases
    coin: auto
    userAgent: Legacy/1
    upstream: {address: '127.0.0.1:28002'}
    prlUpstream: {address: '127.0.0.1:28003'}
    moUpstream: {address: '127.0.0.1:28004', tls: true, fingerprint: '${'ab'.repeat(32)}'}
    connection: {bind: '127.0.0.1:0'}\n`), 'utf8');
        const stored = name => JSON.parse(execFileSync('python', ['-B', '-c',
            'import json,sys,yaml; print(json.dumps(yaml.safe_load(open(sys.argv[1],encoding="utf-8"))["pools"]))', file], {encoding:'utf8'})).find(p => p.name === name);
        let logs=''; const boot=()=>{server=spawn(executable,['-config',file],{cwd:dir,windowsHide:true});for(const stream of [server.stdout,server.stderr])stream.on('data', d=>logs+=d);};
        const status = async (route,cookie) => (await fetch(base+route,{headers:cookie?{Cookie:cookie}:{},redirect:'manual'})).status;
        const started=()=>until(async()=>{if(!running(server))throw Error(logs);try{return await status('/api/v1/session')===401;}catch{return false;}},'local server');
        const authOnDisk=()=>JSON.parse(execFileSync('python',['-B','-c','import json,sys,yaml;print(json.dumps(yaml.safe_load(open(sys.argv[1],encoding="utf-8"))["webui"]["auth"]))',file],{encoding:'utf8'}));
        let initialAuth;
        if (!classic) {
            boot();await started();assert.equal(await status('/dashboard'),303);assert.equal(await status('/fees'),404);
            initialAuth=authOnDisk();assert.match(initialAuth.passwordHash,/^\$argon2id\$/);assert.equal(initialAuth.tokenTTLMinutes,0);assert.equal(initialAuth.passwd,undefined);assert.equal(initialAuth.username,undefined);
        }
        edge = spawn(process.env.EDGE_PATH || path.join(process.env['ProgramFiles(x86)'], 'Microsoft/Edge/Application/msedge.exe'),
            ['--headless','--window-size=1600,1000','--disable-gpu','--no-proxy-server','--disable-background-networking','--no-first-run','--no-default-browser-check',
             '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost','--remote-debugging-port=0','--user-data-dir='+path.join(dir,'edge'),'about:blank'], {windowsHide:true});
        let debug = ''; edge.stderr.on('data', d => debug += d);
        const addr = await until(() => { if (!running(edge)) throw Error(debug); return debug.match(/DevTools listening on ws:\/\/(127\.0\.0\.1:\d+)/)?.[1]; }, 'Edge');
        const targets = await (await fetch('http://'+addr+'/json/list')).json();
        ws = new WebSocket(targets.find(x => x.type==='page').webSocketDebuggerUrl); await once(ws,'open');
        const pending = new Map(), errors = [], resources = new Set(), posts = [];
        let seq = 0, expiryExpected=false;
        const send = (method, params={}) => new Promise((resolve,reject) => {
            const id = ++seq; pending.set(id,{resolve,reject}); ws.send(JSON.stringify({id,method,params}));
        });
        ws.addEventListener('message', ({data}) => {
            const m = JSON.parse(data), p = m.params;
            if (m.id) { const cb=pending.get(m.id); pending.delete(m.id); return m.error ? cb.reject(Error(m.error.message)) : cb.resolve(m.result); }
            switch (m.method) {
            case 'Network.responseReceived':
                if (p.response.url.startsWith(base+'/')) resources.add(p.response.url.slice(base.length));
                if (p.response.status >= 400 && !(expiryExpected && p.response.status===401 && p.response.url===base+'/api/v1/session')) errors.push([p.response.status, p.response.url]); break;
            case 'Network.requestWillBeSent':
                if (p.request.method === 'POST' && p.request.url.startsWith(base+'/api/')) posts.push([p.request.url,/\/(?:cfg\/auth|certificates\/import)$/.test(p.request.url)?{}:JSON.parse(p.request.postData||'{}')]); break;
            case 'Network.loadingFailed': if (!p.canceled && p.errorText !== 'net::ERR_ABORTED') errors.push(p.errorText); break;
            case 'Runtime.exceptionThrown': errors.push(p.exceptionDetails.exception?.description || p.exceptionDetails.text); break;
            case 'Runtime.consoleAPICalled': if (p.type==='error') errors.push(p.args.map(x=>x.value||x.description)); break;
            }
        });
        await Promise.all(['Page','Runtime','Network'].map(x => send(x+'.enable')));
        await send('Page.bringToFront');
        await send('Page.addScriptToEvaluateOnNewDocument', {source:`
            window.by = id => document.getElementById(id);
            window.fill = (id,v) => { const n=by(id); if(n.type==='checkbox') n.checked=v; else n.value=v;
                for(const e of ['input','change']) n.dispatchEvent(new Event(e,{bubbles:true})); };
            window.shown = n => !!n && n.getClientRects().length>0;
            window.activeField = id => shown(by(id)) && !by(id).matches(':disabled');
            window.tile = name => [...document.querySelectorAll('.library-record')].find(n=>n.querySelector('h3')?.textContent===name);
            window.action = (name,title) => [...tile(name).querySelectorAll('button')].find(b=>b.textContent.trim()===title);
        `});
        const ev = async expression => {
            const r = await send('Runtime.evaluate',{expression,awaitPromise:true,returnByValue:true});
            if (r.exceptionDetails) throw Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
            return r.result.value;
        };
        const set = (id,v) => ev(`fill(${JSON.stringify(id)},${JSON.stringify(v)})`);
        // A fresh address inherits the miner's UA; a custom value needs the switch off first.
        const setUA = async (id,v) => { await ev(`(()=>{const s=by(${JSON.stringify(id.slice(0,-2)+'InheritUA')}); if(s&&s.checked) s.click()})()`); await set(id,v) };
        const check = async expr => assert.ok(await ev(expr),expr);
        const copyCheck = async () => {
            const text=await ev(`[document.title,document.body.innerText,...Array.from(document.querySelectorAll('[title],[aria-label],[placeholder],[alt]'),n=>['title','aria-label','placeholder','alt'].map(a=>n.getAttribute(a)).join(' '))].join('\\n')`);
            assert.doesNotMatch(text,/dev[\s_-]*fee|开发者(?:费|抽水|抽成)|明抽份额|附加\s*XMR|自动适配混币池|github|重新登[录陆]|仅在密码策略为|切换策略会保留勾选状态/i);
            assert.deepEqual(await ev(`[...document.querySelectorAll('[href]')].map(n=>n.getAttribute('href')).filter(h=>/github/i.test(h))`),[]);
        };
        const ready = async route => until(() => ev(`location.pathname===${JSON.stringify(route)} && document.readyState==='complete' && !window.beforeReload`), route);
        const go = async (route, expected=route) => {
            await ev('window.beforeReload=true'); const nav=await send('Page.navigate',{url:base+route});
            if (nav.errorText) throw Error(nav.errorText); await ready(expected);
            if(expected!=='/login') await check(`!!document.querySelector('section.content') && !document.querySelector('a[href="/fees"]')`);
            if(expected!=='/login') await check(`document.querySelector('footer')?.textContent.trim()==='© 2024 Yihao Li' && !document.querySelector('footer a')`);
        };
        const view = width => send('Emulation.setDeviceMetricsOverride',{width,height:900,deviceScaleFactor:1,mobile:width<576});
        const shot = async name => {
            if (!screenshots) return;
            const {data}=await send('Page.captureScreenshot',{format:'png',captureBeyondViewport:false});
            fs.mkdirSync(screenshots,{recursive:true}); fs.writeFileSync(path.join(screenshots,name+'.png'),Buffer.from(data,'base64'));
        };
        const clickVisible = async selector => {
            const point=await ev(`(()=>{const n=document.querySelector(${JSON.stringify(selector)});n.scrollIntoView({block:'center'});const r=n.getBoundingClientRect(),x=r.x+r.width/2,y=r.y+r.height/2;
                return n.contains(document.elementFromPoint(x,y))?{x,y}:null})()`);
            assert.ok(point,'covered control '+selector);
            for(const type of ['mousePressed','mouseReleased']) await send('Input.dispatchMouseEvent',{type,...point,button:'left',clickCount:1});
        };
        const modal = async title => { await until(() => ev(`document.querySelector('#swal2-title')?.textContent===${JSON.stringify(title)}`), 'modal '+title); await copyCheck(); };
        const toast = async (ok=true) => {
            await until(() => ev(`document.querySelector('.result-toast.tone-${ok?'normal':'danger'}')`), 'result toast');
            await copyCheck();
            await ev('window.beforeReload=true'); // redirecting actions navigate once the toast closes
            await until(() => ev(`!document.querySelector('.result-toast')`), 'toast gone');
        };
        const confirm = async (title, ok=true) => { await modal(title); await ev('Swal.clickConfirm()'); await toast(ok); };
        const leaveModal = async route => { await ready(route); };
        const save = async (create=false, ok=true) => {
            const count=posts.length; await check(`by('pool-form').checkValidity()`); await clickVisible('#pool-form button[type="submit"]');
            await confirm(create?'创建矿池':'修改矿池',ok); assert.equal(posts.length,count+1);
            if(ok) await ready('/pool');
            return posts.at(-1)[1];
        };
        const edit = (name='UiCase') => go('/pool/edit/'+name);
        const difficulty = async (mode, checked) => {
            assert.deepEqual(await ev(`(()=>{const n=by('feeMatchDiff'); return [by('feePasswordMode').value,shown(n.labels[0]),
                n.hasAttribute('aria-describedby'),n.matches(':disabled'),n.checked,activeField('feePassword')];})()`),
                [mode,true,false,mode!=='auto',checked,mode==='fixed' && !await ev(`by('feeEmptyPassword').checked`)]);
        };
        const noOverflow = async route => {
            const w=await ev(`[document.documentElement.scrollWidth,document.documentElement.clientWidth]`);
            if(w[0]>w[1]+1)assert.fail(route+' has horizontal overflow: '+w+' '+JSON.stringify(await ev(`[...document.querySelectorAll('body *')].filter(n=>n.getBoundingClientRect().right>document.documentElement.clientWidth+1).slice(0,8).map(n=>[n.tagName,n.id,n.className,n.getBoundingClientRect().right])`)));
        };
        const checkForm = async () => {
            await check(`!document.querySelector('#moOptions,#moEnabled,#moAddress,#feeMoOverride,#feeMoAddress')`);
            assert.deepEqual(await ev(`[...by('Coin').options].map(n=>n.text)`),['XMR','PRL','XTM-RX','自动']);
            await check(`new Set([...document.querySelectorAll('[id]')].map(n=>n.id)).size===document.querySelectorAll('[id]').length`);
            await check(`[...by('pool-form').querySelectorAll('input,select,textarea')].every(n=>n.labels.length)`);
            for (const [main, fee] of [['up','fee'], ['prl','feePrl'], ['xtm','feeXtm']]) {
                await check(`by('${fee}Custom').closest('[data-endpoint]') === by('${main}Fields') && by('${main}Fields').contains(by('${fee}Address'))`);
            }
            await check(`[...document.querySelectorAll('select[id$="TLS"]')].every(n=>n.options[0].text==='TCP' && n.options[1].text==='SSL/TLS' && n.closest('.input-group').querySelector('.fa-shield-halved'))`);
        };

        const widths=[1440,1280,1200,1199,1024,1023,768,576,575,390,320];
        const routes=['/dashboard','/pool','/pool/create','/pool/edit/Aliases','/pool/worker/Legacy','/certificates','/cfg/edit'];
        const browserCookie=async()=>{const c=(await send('Network.getCookies',{urls:[base]})).cookies.find(x=>x.name==='stratum_admin');assert.ok(c?.httpOnly && c.sameSite==='Strict');return c.name+'='+c.value;};
        const signIn=async pass=>{await set('login-password',pass);await clickVisible('.auth-go');await ready('/dashboard');return browserCookie();};
        const checkBuild=async()=>{
            if(version) assert.equal(await ev(`by('build-version').textContent.trim()`),version);
            if(built) assert.equal(await ev(`by('build-time').dateTime`),built);
        };
        const checkOverview=async width=>{
            await checkBuild();await noOverflow('overview');await copyCheck();
            await check(`document.querySelectorAll('.pool-card').length===2 && !document.querySelector('.progress,.progress-bar')`);
            await check(`[...document.querySelectorAll('.classic-facts dt')].some(n=>n.textContent==='抽水份额') && !document.body.textContent.includes('127.0.0.1:28004')`);
            await check(`[...document.querySelectorAll('.detail-toggle')].every(b=>b.getAttribute('aria-expanded')==='false' && !shown(by(b.getAttribute('aria-controls'))))`);
            assert.deepEqual(await ev(`[...document.querySelectorAll('.pool-name a')].map(a=>a.textContent)`),['Aliases','Legacy']);
            await ev('document.fonts.ready.then(()=>true)');await shot(width+'-dashboard');
            await clickVisible('.detail-toggle');await check(`shown(by('pool-details-0')) && !shown(by('pool-details-1')) && by('pool-details-0').innerText.includes('PRL ·') && by('pool-details-0').closest('[data-pool]').innerText.includes('127.0.0.1:28003')`);
            await check(`!!document.querySelector('.pool-commands a[href="/pool/edit/Aliases"]') && !!document.querySelector('.pool-commands a[href="/pool/worker/Aliases"]')`);
            await noOverflow('expanded details');await shot(width+'-details');await clickVisible('.detail-toggle');await check(`!shown(by('pool-details-0'))`);
        };
        await go('/','/login');
        if (classic) {
            await require('./review_classic.cjs')({base,view,go,ready,send,ev,shot,signIn,oldPass,clickVisible,until,noOverflow,check,errors,posts});
            return;
        }
        if (process.argv.at(-1) === '--style-audit') {
            await require('./review_webui.cjs')({base, view, go, ready, send, ev, shot, signIn, oldPass, clickVisible, modal, until, noOverflow, check, errors});
            return;
        }
        if (shareForms) {
            // Submit HTML forms through Edge: synthetic HTTP clients do not apply Referrer-Policy to Origin.
            await signIn(oldPass);
            const create = '[data-share-form="/shares/create"]', edit = 'article [data-share-form]';
            const submit = '#share-editor [type=submit]', fields = `by('share-editor').querySelector('form').elements`;
            for (const width of [1440, 390, 320]) {
                await view(width);
                for (const route of ['/certificates', '/shares']) {
                    await go(route); await noOverflow(route); await shot(width+'-'+route.slice(1)+'-empty');
                }
            }
            await clickVisible(create);
            await check(`by('share-editor').open && document.activeElement === ${fields}.name && ${fields}.scope.value === '' && !${fields}.showFees.checked`);
            const returned = condition => until(() => {
                assert.deepEqual(errors, [], 'share form navigation failed: '+JSON.stringify(errors));
                return ev(`location.pathname === '/shares' && document.readyState === 'complete' && (${condition})`);
            }, 'return to updated share manager');
            await ev(`${fields}.name.value='合作方看板'; ${fields}.scope.value='all'`);
            await clickVisible(submit);
            await returned(`document.querySelector('article h3')?.textContent === '合作方看板'`);
            const link = await ev(`document.querySelector('[data-share-link]').href`);
            assert.equal((await fetch(link)).status, 200);
            for (const width of [1440, 390, 320]) {
                await view(width); await noOverflow('share list'); await shot(width+'-shares');
                const rows = await ev(`new Set([...document.querySelectorAll('article .btn')].map(b=>Math.round(b.getBoundingClientRect().top))).size`);
                assert.equal(rows, width < 576 ? 2 : 1);
                await clickVisible(edit); await noOverflow('share editor'); await shot(width+'-share-editor');
                await check(`${fields}.scope.value === 'all' && ${fields}.enabled.checked && !${fields}.showFees.checked`);
                await clickVisible('#share-editor [data-close]'); await check(`!by('share-editor').open`);
            }
            await send('Browser.grantPermissions',{origin:base,permissions:['clipboardReadWrite','clipboardSanitizedWrite']});
            await clickVisible('[data-copy-share]');
            await until(()=>ev(`document.querySelector('.result-toast.tone-normal .toast-text')?.textContent === '链接复制成功'`),'copy toast');
            await until(()=>ev(`!document.querySelector('.result-toast')`),'toast gone');
            assert.equal(await ev(`navigator.clipboard.readText()`),link);
            await clickVisible(edit);
            await ev(`${fields}.name.value='已编辑的看板'; ${fields}.showFees.checked=true; ${fields}.enabled.checked=false`);
            await clickVisible(submit);
            await returned(`document.querySelector('article h3')?.textContent === '已编辑的看板' && !document.querySelector('[data-copy-share]')`);
            assert.equal((await fetch(link)).status, 404);
            await clickVisible(edit); await check(`!${fields}.enabled.checked && ${fields}.showFees.checked`);
            await ev(`${fields}.enabled.checked=true`); await clickVisible(submit);
            await returned(`!!document.querySelector('[data-copy-share]')`);
            assert.match(await (await fetch(link)).text(), /已编辑的看板/);
            await clickVisible(edit); await clickVisible('#share-editor [data-close]'); await clickVisible(create);
            await check(`${fields}.name.value === '' && ${fields}.scope.value === '' && !${fields}.showFees.checked && ${fields}.enabled.disabled`);
            await clickVisible('#share-editor [data-close]'); await clickVisible('[data-delete-share] button');
            await modal('删除分享链接'); await ev('Swal.clickConfirm()');
            await returned(`!!document.querySelector('.library-empty') && !document.querySelector('article')`);
            assert.equal((await fetch(link)).status, 404);
            console.log('PASS: share library at 1440/390/320px; create, copy, edit, disable, restore and delete'); return;
        }
        if(process.argv[6]==='--live-dashboard'){
            const cookie=await signIn(oldPass);
            const observed=await require('./test_live_dashboard.cjs')({base,cookie,go,view,shot,ev,clickVisible,checkBuild,noOverflow,until});
            assert.deepEqual(errors,[]);
            const record={passed:true,version,built,browser:(await send('Browser.getVersion')).product,exe_sha256:createHash('sha256').update(fs.readFileSync(executable)).digest('hex'),widths:[1440,390,320],checks:['listener before login','ten local Pearl miners at 1000 H/s = 10 kH/s','worker list','ten accepted receipts','per-route handshake status','scheduled refresh preserves keyed details after insertion','failed refresh retains timestamp and readings','recovery shows new receipts and explicit zero','upstream loss preserves listener and recent error','no horizontal overflow'],errors};
            if(screenshots)fs.writeFileSync(path.join(screenshots,'live.json'),JSON.stringify({...record,observed},null,2)+'\n');
            console.log('PASS: live dashboard, real loopback receipts, state, refresh failure and recovery');return;
        }
        if(process.argv[6]==='--overview'){
            for(const width of [1440,390]){await view(width);await noOverflow('login');await shot(width+'-login')}
            await signIn(oldPass);
            for(const width of [1440,390,320]){
                await view(width);await go('/dashboard');await checkOverview(width);
                await go('/pool');await noOverflow('pool');await check(`!document.querySelector('.progress,.progress-bar')`);
            }
            assert.deepEqual(errors,[]);
            const record={passed:true,version,built,exe_sha256:createHash('sha256').update(fs.readFileSync(executable)).digest('hex'),browser:(await send('Browser.getVersion')).product,widths:[1440,390,320],checks:['build metadata','pool order','share column','row details and controls','no worker bars','no horizontal overflow'],errors};
            if(screenshots)fs.writeFileSync(path.join(screenshots,'overview.json'),JSON.stringify(record,null,2)+'\n');
            console.log('PASS: dashboard metrics, pool details, no miner bars, desktop and mobile');return;
        }
        if(certMode){
            for(const width of [1440,390]){await view(width);await noOverflow('login');await shot(width+'-login')}
            const session=await signIn(oldPass);const api=(action,data)=>fetch(base+'/api/v1/certificates/'+action,{method:'POST',headers:{Cookie:session,'Content-Type':'application/json'},body:JSON.stringify(data)}).then(r=>r.json());
            await go('/certificates');await clickVisible('[data-open="cert-generate"]');
            await ev(`Object.assign(document.querySelector('#cert-generate [name=name]'),{value:'主监听器'});document.querySelector('#cert-generate [name=hosts]').value='localhost, 127.0.0.1'`);
            await clickVisible('#cert-generate [type=submit]');await until(()=>ev(`!!document.querySelector('.library-record')`),'generated certificate');
            await clickVisible('[data-open="cert-rename"]');await ev(`document.querySelector('#cert-rename [name=name]').value='主监听器 TLS'`);await clickVisible('#cert-rename [type=submit]');await until(()=>ev(`document.querySelector('.library-record h3')?.textContent==='主监听器 TLS'`),'rename');
            const list=()=>fetch(base+'/api/v1/certificates',{headers:{Cookie:session}}).then(r=>r.json());const [{ID:id}]=await list();assert.match(id,/^[a-f0-9]{64}$/);
            const pubResponse=await fetch(base+'/api/v1/certificates/'+id+'/public',{headers:{Cookie:session}});assert.equal(pubResponse.status,200);const pem=await pubResponse.text();assert.ok(pem.startsWith('-----BEGIN CERTIFICATE-----')&&!pem.includes('PRIVATE KEY'));
            // Only the ephemeral fixture key, never deployment credentials, is used for the import round trip.
            const pubFile=path.join(dir,'fixture-public.pem'),keyFile=path.join(dir,'fixture-key.pem');fs.writeFileSync(pubFile,pem);fs.copyFileSync(path.join(file+'.keys',id+'.pem'),keyFile);
            const tlsPortProbe=net.createServer().listen(0,'127.0.0.1');await once(tlsPortProbe,'listening');const tlsPort=tlsPortProbe.address().port;await new Promise(r=>tlsPortProbe.close(r));
            await go('/pool/create');await set('Name','ListenerTLS');await set('upAddress','127.0.0.1:1');await set('bind','127.0.0.1:'+tlsPort);await set('listenTLS',true);await set('certificateId',id);await clickVisible('#refreshCerts');await until(()=>ev(`by('certRefreshStatus').textContent==='已刷新'`),'certificate list refresh');await check(`by('certificateId').value===${JSON.stringify(id)}`);
            const created=await save(true);assert.deepEqual(created.connection.tls,{enable:true,certificateId:id});await edit('ListenerTLS');await check(`by('certificateId').value===${JSON.stringify(id)}`);await save();
            const tls=require('node:tls');const socket=tls.connect({host:'127.0.0.1',port:tlsPort,servername:'localhost',ca:pem,rejectUnauthorized:true});try{await once(socket,'secureConnect');assert.equal(socket.getPeerCertificate().fingerprint256.replaceAll(':','').toLowerCase(),id)}finally{socket.destroy()}
            assert.equal((await api('delete',{id})).Result,false);assert.deepEqual((await list())[0].Pools,['ListenerTLS']);
            for(const width of [1440,390]){
                await view(width);await go('/dashboard');await copyCheck();await noOverflow('dashboard');await shot(width+'-dashboard');
                await go('/certificates');await copyCheck();await noOverflow('certificate library');await check(`document.querySelector('.library-record [data-remove]').disabled`);await shot(width+'-certificates');
                await edit('ListenerTLS');await ev(`by('listenTLS').scrollIntoView({block:'center'})`);await noOverflow('TLS picker');await shot(width+'-picker');
            }
            await go('/pool');await ev(`action('ListenerTLS','删除').click()`);await confirm('永久删除矿池');await leaveModal('/pool');await go('/certificates');await clickVisible('[data-remove]');await confirm('删除监听证书');await leaveModal('/certificates');assert.equal((await list()).length,0);
            await clickVisible('[data-open="cert-import"]');await ev(`document.querySelector('#cert-import [name=name]').value='导入测试'`);
            const doc=(await send('DOM.getDocument')).root.nodeId;for(const [n,f] of [['cert',pubFile],['key',keyFile]]){const {nodeId}=await send('DOM.querySelector',{nodeId:doc,selector:`#cert-import [name=${n}]`});await send('DOM.setFileInputFiles',{nodeId,files:[f]})}
            await clickVisible('#cert-import [type=submit]');await until(()=>ev(`document.querySelector('.library-record h3')?.textContent==='导入测试'`),'PEM file import');assert.equal((await list())[0].ID,id);
            assert.deepEqual(errors,[]);const record={passed:true,version,built,browser:(await send('Browser.getVersion')).product,exe_sha256:createHash('sha256').update(fs.readFileSync(executable)).digest('hex'),widths:[1440,390],checks:['generate','rename','public-export','picker-refresh','create-edit','listener-tls-verified','in-use-delete-refused','remove','pem-import'],errors};if(screenshots)fs.writeFileSync(path.join(screenshots,'cert-ui.json'),JSON.stringify(record,null,2)+'\n');console.log('PASS: certificate-library workflow, verified listener handshake, desktop/mobile');return;
        }
        if(process.argv[6]==='--primary-ui') {
            const stable=()=>ev(`document.fonts.ready.then(()=>Promise.all(document.getAnimations().filter(a=>a.effect.getTiming().iterations!==Infinity).map(a=>a.finished.catch(()=>{})))).then(()=>true)`);
            for(const width of [1440,390]) {
                await view(width);await noOverflow('login');await copyCheck();await shot(width+'-login');
                for(const show of [true,false]) {
                    await clickVisible('#show-password');await check(`by('show-password').textContent.trim()==='' && by('show-password').getAttribute('aria-label')==='${show?'隐藏':'显示'}密码' && shown(document.querySelector('.eye-${show?'off':'open'}')) && !shown(document.querySelector('.eye-${show?'open':'off'}')) && by('login-password').type==='${show?'text':'password'}'`);
                }
            }
            const session=await signIn(oldPass);
            const retired=['/fees','/api/v1/fees','/RELEASE.md'];
            for(const route of retired) for(const auth of [undefined,session]) assert.equal(await status(route,auth),404,route);
            assert.deepEqual(await ev(`fetch('/api/v1/session').then(r=>r.json()).then(Object.keys)`),['remainingMs']);
            for(const width of [1440,390]) {
                await view(width);
                for(const route of routes) {
                    await go(route);await noOverflow(route);await copyCheck();
                    if(route==='/dashboard') {
                        await checkOverview(width);
                    }
                    if(route==='/pool/create'||route.startsWith('/pool/edit/')) {
                        await checkForm();await check(`by('upLegend').textContent==='XMR 主上游'`);
                        if(route.startsWith('/pool/edit/')) {await ev(`by('upLegend').scrollIntoView({block:'center'})`);await shot(width+'-primary');}
                    }
                    if(route.startsWith('/pool/worker/')) {
                        // Browser-only rows exercise paging, search and child rows without starting miners.
                        await ev(`(()=>{const dt=$('#miner-table').DataTable();dt.rows.add(Array.from({length:12},(_,i)=>[i+1,'wallet-'+i,'worker-'+i,1,'1 H/s',0,i,'2026-12-02 00:00']));dt.page.len(10).draw();dt.columns.adjust().responsive.recalc()})()`);
                        await clickVisible('#miner-table_next a');await check(`$('#miner-table').DataTable().page.info().page===1`);
                        await ev(`$('#miner-table_filter input').val('worker-11').trigger('keyup')`);await until(()=>ev(`$('#miner-table').DataTable().page.info().recordsDisplay===1`),'worker search');
                        if(width===390){await check(`$('#miner-table').DataTable().responsive.hasHidden()`);await clickVisible('#miner-table tbody tr:first-child td:first-child');await check(`!!document.querySelector('#miner-table tbody tr.child')`)}
                    }
                    if(route==='/certificates' && width===1440) {
                        await clickVisible('[data-widget="fullscreen"]');await until(()=>ev('!!document.fullscreenElement'),'enter fullscreen');
                        await clickVisible('[data-widget="fullscreen"]');await until(()=>ev('!document.fullscreenElement'),'exit fullscreen');
                    }
                }
                await set('passwd', newPass);await set('token-ttl',30);await clickVisible('#admin-user-submit');await modal('修改管理员认证信息');await stable();
                await check(`Swal.getPopup().classList.contains('action-dialog') && Swal.getConfirmButton().textContent==='保存修改' && Swal.getPopup().textContent.includes('30 分钟') && !Swal.getPopup().textContent.includes(${JSON.stringify(newPass)}) && Swal.getPopup().getBoundingClientRect().width<=innerWidth`);
                await shot(width+'-auth-confirm');await clickVisible('.swal2-cancel');await until(()=>ev('!Swal.isVisible()'),'cancel auth');
                assert.equal(posts.length,0);assert.equal(await status('/api/v1/session',session),200);
            }
            await go('/pool/create');await set('Name','MixedPrimary');await set('bind','127.0.0.1:0');await set('upAddress','127.0.0.1:28130');
            const created=await save(true);await edit('MixedPrimary');await set('Coin','auto');await set('prlAddress','127.0.0.1:28131');
            await set('feeCustom',true);await set('feeAddress','127.0.0.1:28133');const edited=await save();await edit('MixedPrimary');
            for(const p of [created,edited,stored('MixedPrimary'),stored('Aliases')]) {assert.ok(!('moUpstream' in p) && !('moUpstream' in p.fee));}
            await check(`by('upAddress').value==='127.0.0.1:28130' && by('feeAddress').value==='127.0.0.1:28133'`);
            await go('/pool');await ev(`action('MixedPrimary','删除').click()`);await modal('永久删除矿池');await stable();
            await check(`Swal.getPopup().classList.contains('tone-danger') && document.activeElement===Swal.getCancelButton()`);
            await shot('390-delete-confirm');await clickVisible('.swal2-cancel');assert.ok(stored('MixedPrimary'));
            await go('/cfg/edit');await set('passwd',newPass);await clickVisible('#admin-user-submit');await modal('修改管理员认证信息');
            await clickVisible('.swal2-confirm');await toast(true);await ready('/login');
            assert.equal(await status('/api/v1/session',session),401);await signIn(newPass);
            assert.deepEqual(errors,[]);const browser=await send('Browser.getVersion');
            if(screenshots) fs.writeFileSync(path.join(screenshots,'ui-results.json'),JSON.stringify({passed:true,version,built,browser:browser.product,exe_sha256:createHash('sha256').update(fs.readFileSync(executable)).digest('hex'),footer:'© 2024 Yihao Li',github_links:0,fee_details_in_ui:false,share_label:'抽水份额',primary_label:'XMR 主上游',routes:['/login',...routes],not_served:retired,widths:[1440,390],form_posts:posts.length,errors},null,2)+'\n');
            console.log('PASS: single XMR primary, eye icons, auth save/cancel, delete cancel, seven pages on desktop/mobile, no public fee details or GitHub links');return;
        }
        const loginOffsets=[];
        for(const width of widths){
            await view(width);await noOverflow('login @'+width);await copyCheck();
            await check(`!document.querySelector('.auth-still, img[src*="login_glasses"]') && !by('username') && by('login-password').type==='password' && document.querySelector('.auth-go').disabled`);
            const [dx,dy]=await ev(`(()=>{const r=document.querySelector('.auth-card').getBoundingClientRect();return [r.x+r.width/2-innerWidth/2,r.y+r.height/2-innerHeight/2]})()`);
            assert.ok(Math.abs(dx)<=1 && Math.abs(dy)<=1,`login @${width}: offset ${dx},${dy}`);loginOffsets.push({width,dx,dy});
            if([1440,390].includes(width))await shot(width+'-login');
        }
        await clickVisible('#show-password');await check(`by('login-password').type==='text'`);await clickVisible('#show-password');
        await clickVisible('label[for="login-remember"]');let session=await signIn(oldPass);
        const callLogin = password=>fetch(base+'/login',{method:'POST',body:new URLSearchParams({password}),redirect:'manual'});
        const wrong=await callLogin('wrong');assert.equal(wrong.status,401);assert.equal(wrong.headers.get('Set-Cookie'),null);assert.ok((await wrong.text()).includes('密码不正确'));
        assert.equal(await status('/fees',session),404);
        // No expiry still means process-bound. Reuse the real browser cookie after a real restart.
        const closed=once(server,'exit');server.kill();await closed;boot();await started();assert.equal(await status('/api/v1/session',session),401);
        await go('/cfg/edit','/login');session=await signIn(oldPass);await go('/','/dashboard');
        for (const width of widths) {
            const cols=width>=1200?4:2;
            await view(width); await go('/dashboard'); await ev('document.fonts.ready.then(()=>true)');
            const cards=await ev(`[...document.querySelector('.dashboard-summary').children].map(n=>{const r=n.getBoundingClientRect(),v=n.querySelector('strong');return {top:r.top,w:r.width,h:r.height,clip:v.scrollWidth>v.clientWidth+1}})`);
            assert.equal(cards.length,4); assert.equal(new Set(cards.map(c=>Math.round(c.top))).size,4/cols);
            for (const c of cards) assert.ok(!c.clip && Math.abs(c.w-cards[0].w)<=1 && cards.filter(x=>Math.abs(x.top-c.top)<=1).every(x=>Math.abs(x.h-c.h)<=1),`card alignment at ${width}`);
            await checkBuild();
            await noOverflow('dashboard @'+width);
            for (const route of routes) {
                if (route!=='/dashboard') await go(route);
                await noOverflow(route+' @'+width);
                await copyCheck();
                const expected=route.startsWith('/pool')?'/pool':route;
                assert.equal(await ev(`document.querySelector('.rail-link[aria-current]')?.pathname`),expected);
                if(width>900) await check(`!by('admin-nav').inert && Math.abs(by('admin-nav').getBoundingClientRect().right-by('workspace').getBoundingClientRect().left)<1`);
                else await check(`by('admin-nav').inert && by('workspace').getBoundingClientRect().left===0 && shown(document.querySelector('.compact-search'))`);
                if(route==='/pool') await check(`!!document.querySelector('.library-record') && [...document.querySelectorAll('.library-record .library-actions')].every(group=>new Set([...group.children].map(n=>Math.round(n.getBoundingClientRect().top))).size===${width<576?2:1})`);
                if(route==='/pool/create') {
                    assert.equal(await ev(`by('Name').getBoundingClientRect().height`),width>900?36:44);
                    await check(`by('feeMatchDiff').labels[0].querySelector('.switch-track').getBoundingClientRect().width===${width>900?34:46}`);
                    for(const on of [true,false]){await set('feeMatchDiff',on);await ev(`Promise.all(document.getAnimations().map(a=>a.finished.catch(()=>{}))).then(()=>true)`);await check(`(()=>{const track=by('feeMatchDiff').labels[0].firstElementChild,r=track.getBoundingClientRect(),label=track.parentNode.getBoundingClientRect(),s=getComputedStyle(track,'::after'),k=parseFloat(s.width),inset=parseFloat(getComputedStyle(track).paddingLeft),dx=new DOMMatrix(s.transform==='none'?'':s.transform).m41;return Math.abs(r.top+r.height/2-label.top-label.height/2)<1 && Math.abs(k+2*inset-r.height)<1 && Math.abs(dx-(${on}?r.width-r.height:0))<1})()`);}
                }
                if([1440,390].includes(width)) await shot(width+'-'+route.split('/').slice(1,3).join('-'));
            }
            if ([1440,390].includes(width)) {
                const findButton = width>900 ? '#nav-search' : '.compact-search';
                if(width<=900) { await clickVisible('#nav-toggle'); await ev(`Promise.all(by('admin-nav').getAnimations().map(a=>a.finished)).then(()=>true)`); }
                await clickVisible('.rail-link[href="/dashboard"]'); await ready('/dashboard');
                if (width===1440) {
                    await clickVisible('[data-widget="fullscreen"]'); await until(()=>ev('!!document.fullscreenElement'),'enter fullscreen').catch(async err=>{throw Error(err.message+' '+JSON.stringify({browser:errors,focus:await ev('[document.fullscreenEnabled,document.hasFocus(),document.activeElement.outerHTML.slice(0,160)]')}));});
                    await clickVisible('[data-widget="fullscreen"]'); await until(()=>ev('!document.fullscreenElement'),'leave fullscreen');
                }
                await clickVisible(findButton); await check(`by('page-finder').open && document.activeElement.type==='search'`);
                await send('Input.insertText',{text:'不存在'}); await until(()=>ev(`shown(document.querySelector('.finder-empty'))`),'empty search');
                await ev(`document.activeElement.select()`); await send('Input.insertText',{text:'创建'});
                await clickVisible('.finder-results a:not([hidden])'); await ready('/pool/create');
                await clickVisible(findButton); await send('Input.dispatchKeyEvent',{type:'keyDown',key:'Escape',code:'Escape',windowsVirtualKeyCode:27});
                await send('Input.dispatchKeyEvent',{type:'keyUp',key:'Escape',code:'Escape',windowsVirtualKeyCode:27});
                await check(`!by('page-finder').open && document.activeElement.matches(${JSON.stringify(findButton)})`);
            }
        }
        await view(1280); await go('/pool/create'); await checkForm();
        await difficulty('auto',false); await clickVisible('label[for="feeMatchDiff"]'); await difficulty('auto',true);
        for(const mode of ['fixed','inherit','auto']) { await set('feePasswordMode',mode); await difficulty(mode,true); }
        for(const coin of ['prl','xtmrx','auto','xmr']) {
            await set('Coin',coin); assert.deepEqual(await ev(`[activeField('prlAddress'),activeField('xtmEnabled'),activeField('feeCustom'),activeField('feePrlCustom'),activeField('feeXtmCustom')]`),[coin==='auto',coin==='auto',true,coin==='auto',false]);
        }
        await set('Name','UiCase'); await set('bind','127.0.0.1:0'); await set('upAddress','127.0.0.1:65536'); await check(`!by('upAddress').validity.valid`);
        await clickVisible('#pool-form button[type="submit"]'); await check(`document.activeElement.id==='upAddress' && !Swal.isVisible()`); assert.equal(posts.length,0);
        await set('upAddress','127.0.0.1:28005'); await setUA('upUA','字'.repeat(60)); await check(`!by('upUA').validity.valid`); await setUA('upUA','User/1');
        await set('listenTLS',true); await check(`activeField('certificateId') && by('certificateId').validity.valueMissing`); await set('listenTLS',false);
        await set('upTLS',true); await set('upPinEnabled',true); await set('upPin','abcd'); await check(`by('upPin').validity.patternMismatch`);
        await set('upPin','cd'.repeat(32)); await set('upProfile','firefox'); await set('upProxyEnabled',true); await set('upProxy','127.0.0.1:1080');
        await set('camEnable',true); await set('camBody','first\nsecond'); await set('camMode','redirect'); await set('camRedirect','ftp://example.org');
        await check(`!by('camRedirect').validity.valid && !activeField('camBody')`); await set('camMode','page');
        await set('feePct','1'); await check(`by('feeWallet').validity.valueMissing`); await set('feeWallet','fee');
        await set('feeCustom',true); await set('feeAddress','127.0.0.1:28006'); await set('feeUA','Fee/2');
        await set('feePasswordMode','fixed'); await set('feePassword','fixture-fee-secret');
        let payload=await save(true);
        assert.equal(payload.fee.matchDifficulty,true); assert.equal(payload.connection.camouflage.redirect,''); assert.equal(payload.connection.camouflage.body,'first\nsecond');
        assert.equal(payload.upstream.fingerprint,'cd'.repeat(32)); assert.equal(payload.fee.upstream.userAgent,'Fee/2'); assert.equal(stored('UiCase').fee.matchDifficulty,true);
        await edit(); await checkForm(); await difficulty('fixed',true);
        await check(`!document.documentElement.outerHTML.includes('fixture-fee-secret') && by('feePassword').value==='' && by('feeUA').value==='Fee/2' && by('upUA').value==='User/1' && by('upPinEnabled').checked`);
        await set('Coin','auto'); await set('prlAddress','127.0.0.1:28007'); await setUA('prlUA','PRL/3'); await set('xtmEnabled',true); await set('xtmAddress','127.0.0.1:28008'); await setUA('xtmUA','XTM/4');
        const feeRoutes=[['upstream','fee',28006,'Fee/2'],['prlUpstream','feePrl',28101,'PearlFee/1'],['xtmrxUpstream','feeXtm',28102,'TariFee/2']];
        for (const [,id,port,ua] of feeRoutes.slice(1)){await clickVisible('label[for="'+id+'Custom"]');await set(id+'Address','127.0.0.1:'+port);await set(id+'UA',ua);}
        await set('feePrlTLS',true);await set('feePrlPinEnabled',true);await set('feePrlPin','ac'.repeat(32));await set('feePrlProfile','firefox');
        await set('feeXtmProxyEnabled',true);await set('feeXtmProxy','127.0.0.1:1088');
        await set('upTLS',false); await set('upProxyEnabled',false); await set('camMode','redirect'); await set('camRedirect','https://example.org/next');
        await view(390); await noOverflow('edit'); await check(`!activeField('upPin') && activeField('feeAddress') && activeField('xtmAddress')`);
        payload=await save(); assert.equal(payload.keepFeePassword,true); assert.equal(payload.connection.camouflage.body,'');
        assert.equal(payload.upstream.proxy,''); assert.equal(payload.upstream.fingerprint,''); assert.equal(payload.upstream.tlsProfile,''); assert.equal(stored('UiCase').fee.password,'fixture-fee-secret');
        await edit(); await difficulty('fixed',true); await check(`by('xtmUA').value==='XTM/4' && by('prlUA').value==='PRL/3' && by('camMode').value==='redirect'`);
        const allSaved=stored('UiCase').fee;
        for (const [key,id,port,ua] of feeRoutes){assert.equal(allSaved[key].address,'127.0.0.1:'+port);assert.equal(allSaved[key].userAgent,ua);await check(`by('${id}Custom').checked && by('${id}Address').value==='127.0.0.1:${port}' && by('${id}UA').value==='${ua}'`);}
        assert.equal(allSaved.prlUpstream.fingerprint,'ac'.repeat(32));assert.equal(allSaved.xtmrxUpstream.proxy,'127.0.0.1:1088');await check(`by('feePrlTLS').value==='true' && by('feePrlProfile').value==='firefox' && by('feePrlPin').value==='${'ac'.repeat(32)}' && by('feeXtmProxy').value==='127.0.0.1:1088'`);
        for(const width of [1440,390]){await view(width);await ev(`by('feePrlOverride').scrollIntoView({block:'center'})`);await noOverflow('per-route settings @'+width);await copyCheck();await shot(width+'-auto-fees');}
        await set('feePrlCustom',false);await save();await edit();const cleared=stored('UiCase').fee;
        for(const key of ['upstream','xtmrxUpstream'])assert.deepEqual(cleared[key],allSaved[key]);assert.equal(cleared.prlUpstream,undefined);await check(`!by('feePrlCustom').checked && !activeField('feePrlAddress')`);
        await set('feeEmptyPassword',true); await set('camEnable',false); await set('xtmEnabled',false); payload=await save();assert.deepEqual(stored('UiCase').fee.xtmrxUpstream,allSaved.xtmrxUpstream);
        assert.deepEqual(payload.autoRoutes,{xmr:true,prl:true,xtmrx:false});assert.equal(payload.xtmrxUpstream.address,'127.0.0.1:28008'); assert.equal(stored('UiCase').fee.password||'','');
        await edit();await set('xmrEnabled',false);await set('prlEnabled',false);const beforeEmpty=posts.length;
        await clickVisible('#pool-form button[type="submit"]');await check(`shown(by('autoRoutesError')) && !Swal.isVisible()`);assert.equal(posts.length,beforeEmpty);
        await set('prlEnabled',true);await check(`!shown(by('autoRoutesError')) && by('pool-form').checkValidity()`);await save();await edit();
        await check(`!activeField('upAddress') && activeField('prlAddress') && !activeField('xtmAddress')`);
        for (const mode of ['inherit','auto']) {
            await edit(); await set('feePasswordMode',mode); await difficulty(mode,true); await save();
            assert.equal(stored('UiCase').fee.matchDifficulty,true); await edit(); await difficulty(mode,true);
        }
        await ev(`by('feeMatchDiff').labels[0].click()`); await set('feePasswordMode','fixed'); await save(); await edit(); await difficulty('fixed',false);
        assert.equal(stored('UiCase').fee.matchDifficulty||false,false);
        await edit('Legacy'); await check(`by('Coin').value==='xmr'`); await set('upAddress','127.0.0.1:28009'); await save(); assert.equal(stored('Legacy').coin,'xmr');
        await edit('Aliases'); await check(`by('upUA').placeholder==='Legacy/1'`); await setUA('upUA','Primary/5'); await save(); await edit('Aliases');
        await check(`by('upUA').value==='Primary/5'`); assert.equal(stored('Aliases').userAgent,'Legacy/1'); assert.equal(stored('Aliases').moUpstream,undefined);
        await go('/pool/create');await set('Coin','auto');await set('Name','AutoNew');await set('bind','127.0.0.1:0');await set('xtmEnabled',true);
        for(const [i,id] of ['up','prl','xtm'].entries())await set(id+'Address','127.0.0.1:'+(28200+i));
        for(const [,id,port] of feeRoutes){await set(id+'Custom',true);await set(id+'Address','127.0.0.1:'+port);}
        await save(true);await edit('AutoNew');const created=stored('AutoNew');assert.equal(created.coin,'auto');
        for(const [key,id,port] of feeRoutes){assert.equal(created.fee[key].address,'127.0.0.1:'+port);await check(`activeField('${id}Address') && by('${id}Address').value==='127.0.0.1:${port}'`);}
        await go('/pool/create'); await set('Name','UiCase'); await set('bind','127.0.0.1:0'); await set('upAddress','127.0.0.1:1'); await save(true,false);
        for (const route of ['/pool','/pool/worker/UiCase','/cfg/edit']) { await go(route); await noOverflow(route); }
        await go('/pool/worker/UiCase'); await check(`$.fn.dataTable.isDataTable('#miner-table')`);
        // Exercise the responsive details view without starting a miner. This row exists only in the browser.
        await ev(`window.dt=$('#miner-table').DataTable(); dt.row.add(['1','4'+'x'.repeat(94),'worker-'+ 'm'.repeat(42),'1','0','fee-detail','share-detail','time-detail']).draw(); void dt.responsive.recalc()`);
        await noOverflow('95-character wallet and long worker name');
        await check(`dt.responsive.hasHidden()`); await ev(`document.querySelector('#miner-table tbody tr td').click()`);
        await check(`!!document.querySelector('#miner-table tr.child')`); await noOverflow('expanded miner details');
        await ev(`void dt.search('not-in-table').draw()`); await check(`dt.rows({search:'applied'}).count()===0`);
        await go('/pool'); await ev(`action('UiCase','停止监听').click()`); await confirm('停止监听'); await leaveModal('/pool'); await check(`!!action('UiCase','启动监听')`);
        const startButton='.pool-commands:has(a[href="/pool/edit/UiCase"]) button';
        await go('/dashboard');await check(`document.querySelector(${JSON.stringify(startButton)}).textContent.includes('启动')`);
        await clickVisible(startButton);await confirm('启动监听');await leaveModal('/dashboard');await go('/pool');await check(`!!action('UiCase','停止监听')`);
        await ev(`action('UiCase','删除').click()`); await modal('永久删除矿池'); await ev('Swal.clickCancel()'); await until(()=>ev('!Swal.isVisible()'),'cancel delete'); assert.ok(stored('UiCase'));
        for(const name of ['UiCase','Legacy','Aliases','AutoNew']) {
            await ev(`action(${JSON.stringify(name)},'删除').click()`); await confirm('永久删除矿池'); await leaveModal('/pool'); assert.equal(stored(name),undefined);
        }
        await go('/dashboard'); await check(`document.querySelector('section.content').textContent.includes('尚未配置矿池')`);
        assert.equal(await status('/pool/worker/UiCase',session),404);
        await go('/cfg/edit'); await set('passwd',newPass); await ev(`by('admin-user-submit').click()`); await confirm('修改管理员认证信息');
        await leaveModal('/login');assert.equal(await status('/api/v1/session',session),401);assert.equal((await callLogin(oldPass)).status,401);
        session=await signIn(newPass);await go('/cfg/edit');await check(`by('passwd').value==='' && !by('username') && by('token-ttl').value==='0'`);
        const updated=authOnDisk();assert.notEqual(updated.passwordHash,initialAuth.passwordHash);assert.ok(!fs.readFileSync(file,'utf8').includes(newPass));
        await set('token-ttl',1);await clickVisible('#admin-user-submit');await confirm('修改管理员认证信息');await leaveModal('/login');assert.equal(await status('/api/v1/session',session),401);
        const timed=authOnDisk();assert.deepEqual(timed,{...updated,tokenTTLMinutes:1});session=await signIn(newPass);await go('/cfg/edit');await check(`by('token-ttl').value==='1'`);
        const remaining=await ev(`fetch('/api/v1/session').then(r=>r.json()).then(v=>v.remainingMs)`);assert.ok(remaining>0 && remaining<=60000);expiryExpected=true;
        await delay(remaining+150);await ready('/login');assert.equal(await status('/api/v1/session',session),401);expiryExpected=false;
        session=await signIn(newPass);await clickVisible('form[action="/logout"] button');await ready('/login');assert.equal(await status('/api/v1/session',session),401);
        assert.deepEqual(errors,[]);
        if (screenshots) {
            const browser=await send('Browser.getVersion');
            fs.writeFileSync(path.join(screenshots,'ui-results.json'), JSON.stringify({
                passed:true,exe_sha256:createHash('sha256').update(fs.readFileSync(executable)).digest('hex'),
                version,built,browser:browser.product,completed_utc:new Date().toISOString(),
                widths,routes,login_widths:widths,login_offsets_px:loginOffsets,copy_checked:true,auto_fee_routes:feeRoutes.map(([key])=>key),auth_checks:['legacy-migration','password-only','http-only-cookie','restart','password-rotation','ttl-only-edit','timed-expiry','logout'],form_posts:posts.length,local_paths:[...resources].sort(),errors
            },null,2)+'\n');
        }
        console.log(`PASS: ${widths.length} widths × ${routes.length} admin pages; desktop sidebar and mobile drawer, search, focus, ${posts.length} form posts; three password modes and YAML round trips; TLS, routes, empty state, pool lifecycle, admin credentials, retired /fees; ${resources.size} local paths; no browser errors.`);
    } finally {
        if(ws) ws.close();
        if(running(edge)) { try {execFileSync('taskkill',['/PID',String(edge.pid),'/T','/F'],{stdio:'ignore'});} catch {} }
        if(running(server)) { const closed=once(server,'exit'); server.kill(); await closed; }
        fs.rmSync(dir,{recursive:true,force:true,maxRetries:8,retryDelay:100});
    }
}
run().catch(err=>{console.error(err);process.exitCode=1;});
