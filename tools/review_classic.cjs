// Focused review of the real embedded templates and search API, using the
// in-memory pools in TestClassicUIBrowser. No miner or pool sockets are used.
const assert = require('node:assert/strict');

module.exports = async function review({base,view,go,ready,send,ev,shot,signIn,oldPass,clickVisible,until,noOverflow,check,errors,posts}) {
    const name = '01 华东联合池', edit = '/pool/edit/'+encodeURIComponent(name);
    const first = `document.querySelector('#finder-results [aria-selected="true"]')`;
    const key = async (key, code, n, modifiers=0) => {
        for (const type of ['keyDown','keyUp']) await send('Input.dispatchKeyEvent',{type,key,code,windowsVirtualKeyCode:n,modifiers});
    };
    const settled = () => ev(`document.fonts.ready.then(()=>Promise.all(document.getAnimations().filter(a=>a.effect.getTiming().iterations!==Infinity).map(a=>a.finished.catch(()=>{})))).then(()=>true)`);
    const finderReady = async () => {
        try { await until(()=>ev(`by('page-finder').open && /^共/.test(by('finder-status').textContent) && document.activeElement===by('finder-query')`),'pool index'); }
        catch (err) { throw Error(err.message+' '+JSON.stringify(await ev(`[location.href,by('page-finder').open,by('finder-status').textContent,document.activeElement.id]`))); }
    };
    const query = async text => { await ev(`by('finder-query').focus();by('finder-query').select()`); await send('Input.insertText',{text}); };
    const openKeys = async () => { await key('k','KeyK',75,2); await finderReady(); };
    const jump = async (text, route, anchor) => {
        await query(text); await check(`${first}?.hash === ${JSON.stringify('#'+anchor)}`);
        await key('Enter','Enter',13); await ready(route);
        await until(()=>ev(`location.hash===${JSON.stringify('#'+anchor)} && document.activeElement===by(${JSON.stringify(anchor)})`),'focused '+anchor);
    };

    assert.equal((await fetch(base+'/api/v1/search/pools')).status,401);
    // Pre-login surface: no icon, no product or mining wording, no console scripts.
    const probe = async path => { const r = await fetch(base+path,{redirect:'manual'}); return [r.status, await r.text(), [...r.headers]]; };
    await view(1440); await settled();
    await check(`!document.querySelector('link[rel~="icon"]:not([href^="data:"])') && document.title==='登录' && !/stratum|yihao|矿池|矿机|算力|抽水|pool-/i.test(document.documentElement.outerHTML) && shown(by('login-remember').closest('.auth-remember').querySelector('.switch-track'))`);
    for (const path of ['/assets/js/api.js','/assets/js/workspace.js','/assets/js/dashboard.js','/assets/js/pool-form.js','/assets/js/share-manager.js','/assets/css/workers.css','/assets/brand.svg','/assets/plugins/jquery/jquery.min.js','/assets/plugins/sweetalert2/sweetalert2.min.css','/assets//js/api.js','/favicon.ico']) {
        const [status, body] = await probe(path);
        assert.equal(status, 404, path+' must stay unreachable before login');
        assert.doesNotMatch(body, /stratum|yihao|<svg/i, path);
    }
    // The framework only normalises the trailing slash here; no file is served.
    const [dirStatus, dirBody] = await probe('/assets/');
    assert.ok(dirStatus === 301 || dirStatus === 404, '/assets/ directory must not list anything');
    assert.doesNotMatch(dirBody, /stratum|yihao|<svg/i);
    for (const path of ['/assets/css/workspace.css','/assets/css/login.css','/assets/js/login.js','/assets/plugins/fontawesome-free/css/all.min.css']) {
        assert.equal((await probe(path))[0], 200, path+' is needed by the login page');
    }
    const [loginStatus,, loginHeaders] = await probe('/login');
    assert.equal(loginStatus, 200);
    assert.doesNotMatch(JSON.stringify(loginHeaders), /server|powered|stratum|iris/i, 'login response headers must stay generic');
    await shot('desktop-login');
    await view(390); await settled(); await shot('390-login'); await view(1440); await settled();
    const cookie = await signIn(oldPass);
    for (const path of ['/assets/js/api.js','/assets/js/dashboard.js','/assets/brand.svg','/assets/plugins/jquery/jquery.min.js']) {
        assert.equal((await fetch(base+path,{headers:{Cookie:cookie}})).status, 200, path+' must load once signed in');
    }
    const index = await fetch(base+'/api/v1/search/pools',{headers:{Cookie:cookie}});
    assert.equal(index.status,200); assert.equal(index.headers.get('cache-control'),'no-store');
    const json = await index.text(); assert.doesNotMatch(json,/fixture-private|warmProfiles|passwordHash/);
    const hits = JSON.parse(json);
    assert.ok(hits.some(h=>h.detail.includes('reserve.example.test') && h.href.endsWith('#xtmEnabled') && h.detail.includes('未启用')));
    // Every indexed setting must resolve to a visible control on the real edit form.
    for (const pool of new Set(hits.map(h=>h.pool))) {
        const group=hits.filter(h=>h.pool===pool && h.href.includes('#')), url=new URL(group[0].href,base);
        await go(url.pathname+url.search,url.pathname);
        const ids=[...new Set(group.map(h=>new URL(h.href,base).hash.slice(1)))];
        assert.deepEqual(await ev(`${JSON.stringify(ids)}.filter(id=>!shown(by(id)) || by(id).matches(':disabled'))`),[]);
        assert.equal(await ev(`by('Name').value`), pool);
    }

    await go('/dashboard'); await settled(); await noOverflow('desktop dashboard'); await shot('desktop-dashboard');
    await check(`document.querySelector('.crumb').textContent.trim()==='StratumProxy'`);
    await clickVisible('.detail-toggle'); await check(`shown(by('pool-details-0')) && by('pool-details-0').innerText.includes('2038 / 4 / 0')`);
    await clickVisible('#nav-toggle'); await check(`by('nav-toggle').getAttribute('aria-expanded')==='false' && !shown(by('nav-search').firstElementChild)`);
    await clickVisible('#nav-toggle'); await clickVisible('#nav-search'); await finderReady();
    await query('联合池 prl'); await check(`document.querySelectorAll('#finder-results a').length>=3 && by('finder-results').innerText.includes('prl.example.test:4444')`);
    const old=await ev(`${first}.id`); await key('ArrowDown','ArrowDown',40); assert.notEqual(await ev(`${first}.id`),old); await key('ArrowUp','ArrowUp',38);
    await shot('desktop-search'); await jump('PRL.EXAMPLE.TEST:4444',edit,'prlAddress');
    assert.equal(await ev(`by('prlAddress').value`),'prl.example.test:4444');
    await openKeys(); await jump('７１１１',edit,'bind'); await openKeys(); await jump('reserve.example.test',edit,'xtmEnabled');
    await check(`!by('xtmEnabled').checked && !shown(by('xtmAddress'))`);
    await openKeys(); await jump('令牌','/cfg/edit','token-ttl');
    await openKeys(); await query('xxxx-没有这条配置'); await check(`shown(document.querySelector('.finder-empty')) && !${first}`);
    await key('Escape','Escape',27); await check(`!by('page-finder').open`);

    // The plain checkboxes are gone: every toggle is a pool-form switch now.
    await go('/shares'); await settled(); await noOverflow('desktop shares');
    await clickVisible('[data-share-form="/shares/create"]');
    await check(`by('share-editor').open && shown(by('share-show-fees')) && !!by('share-show-fees').closest('.pool-switch').querySelector('.switch-track') && !by('share-show-fees').checked && by('share-enabled').closest('.pool-switch').hidden && by('share-enabled').disabled`);
    await clickVisible('label[for="share-show-fees"]'); await check(`by('share-show-fees').checked`);
    await shot('desktop-share-switch');
    await clickVisible('[data-close]'); await check(`!by('share-editor').open`);

    // The unauthenticated board must not carry the product name or copyright either.
    const link = await ev(`document.querySelector('[data-share-link]')?.getAttribute('href')`);
    assert.ok(link, 'fixture share link missing');
    const board = await fetch(base+link);
    assert.equal(board.status, 200);
    const boardHtml = await board.text();
    assert.match(boardHtml, /矿池看板/);
    assert.doesNotMatch(boardHtml, /只读看板|Yihao Li|StratumProxy|<footer|rel="icon"|brand\.svg/);

    // Operation results are motionless corner toasts; confirmations stay modal.
    const toastGone = () => until(()=>ev(`!document.querySelector('.result-toast')`),'toast gone');
    await clickVisible('[data-copy-share]');
    await until(()=>ev(`document.querySelector('.result-toast.tone-normal .toast-text')?.textContent==='链接复制成功'`),'copy toast');
    await shot('desktop-copy-toast');
    await check(`(()=>{const r=document.querySelector('.result-toast').getBoundingClientRect();return r.right>innerWidth-40 && r.top>=50 && r.top<130 && r.width<=420 && r.width>=180 && r.height<120})()`);
    await toastGone();
    await ev(`void resultToast(false,'示例失败消息')`);
    await until(()=>ev(`document.querySelector('.result-toast.tone-danger .toast-text')?.textContent==='示例失败消息'`),'failure toast');
    await ev(`void resultToast(true,'第二条消息')`);
    await until(()=>ev(`document.querySelectorAll('.result-toast').length===2`),'stacked toasts');
    await check(`(()=>{const [a,b]=[...document.querySelectorAll('.result-toast')].map(n=>n.getBoundingClientRect());return b.top>=a.bottom && Math.abs(b.right-a.right)<1})()`);
    await shot('desktop-toast-stack');
    await clickVisible('.result-toast .toast-close');
    await until(()=>ev(`document.querySelectorAll('.result-toast').length===1`),'toast closed by button');
    await toastGone();

    // Fresh addresses inherit the miner's UA; the input only appears when they do not.
    const uaHidden = id => `(getComputedStyle(by('${id}UAFields')).visibility==='hidden')`;
    await go('/pool/create'); await settled();
    await check(`by('upInheritUA').checked && ${uaHidden('up')} && by('upUA').matches(':disabled')`);
    // The switch has its own line above protocol and address; the UA field always holds its slot.
    const row = `(()=>{const r=n=>{const b=n.getBoundingClientRect();return [b.left,b.right,b.top,b.bottom]};return {s:r(by('upInheritUA').closest('.pool-switch')),t:r(by('upTLS').closest('.form-group')),a:r(by('upAddress')),u:r(by('upUAFields'))}})()`;
    const on = await ev(row);
    assert.ok(on.s[3] <= on.t[2] + 1 && Math.abs(on.s[0] - on.t[0]) <= 1 && Math.abs(on.t[3] - on.a[3]) <= 1 && on.t[1] <= on.a[0] + 1 && on.a[1] <= on.u[0] + 1 && Math.abs(on.u[3] - on.a[3]) <= 1, 'inherit switch sits above the row ' + JSON.stringify(on));
    await clickVisible('label[for="upInheritUA"]');
    await check(`!by('upInheritUA').checked && !${uaHidden('up')} && !by('upUA').matches(':disabled')`);
    // Turning inheritance off must not move or resize the address.
    const off = await ev(row);
    assert.ok(Math.abs(off.a[1] - off.a[0] - (on.a[1] - on.a[0])) <= 1 && Math.abs(off.a[0] - on.a[0]) <= 1 && Math.abs(off.u[0] - on.u[0]) <= 1 && Math.abs(off.u[3] - off.a[3]) <= 1, 'address keeps its width ' + JSON.stringify(off));
    await shot('desktop-upstream-ua');
    await clickVisible('label[for="upInheritUA"]'); await check(`by('upInheritUA').checked && ${uaHidden('up')}`);

    // Fee addresses have no inherit switch: their UA field is simply part of the row.
    await check(`!by('feeInheritUA') && !by('feeUAFields') && by('feeUA') && by('feeUA').matches(':disabled')`);
    await clickVisible('label[for="feeCustom"]');
    await check(`shown(by('feeUA')) && shown(by('feeAddress')) && !by('feeUA').matches(':disabled') && by('feeUA').getBoundingClientRect().top === by('feeAddress').getBoundingClientRect().top`);
    await shot('desktop-fee-upstream');
    await clickVisible('label[for="feeCustom"]');

    for (const width of [390,320]) {
        await view(width); await go('/dashboard'); await settled(); await noOverflow('mobile dashboard '+width); await shot(width+'-dashboard');
        await check(`by('admin-nav').inert && shown(document.querySelector('.compact-search'))`);
        await clickVisible('#nav-toggle'); await settled(); await check(`!by('admin-nav').inert && !document.querySelector('.rail-shade').hidden`);
        if (width===390) await shot('390-navigation');
        await clickVisible('#nav-search'); await finderReady(); await check(`by('admin-nav').inert`);
        await query('联合池 PRL'); await noOverflow('mobile search '+width); await shot(width+'-search');
        await jump('east/2',edit,'prlUA'); await noOverflow('mobile editor '+width);
        // The switch has its own line; narrow screens wrap the address and collapse the unused UA slot.
        await check(`(()=>{const g=n=>n.getBoundingClientRect(),s=g(by('upInheritUA').closest('.pool-switch')),t=g(by('upTLS').closest('.form-group')),a=g(by('upAddress')),row=g(by('upAddress').closest('.upstream-row'));return s.bottom<=t.top+1 && (t.right<=a.left+1 || a.top>=t.bottom-1) && a.right<=row.right+1 && row.right<=innerWidth+1})()`);
        await check(`!shown(by('upUAFields'))`);
        if (width===390) await shot('390-pool-setting');
        await clickVisible('.compact-search'); await finderReady(); await query('tari 备用');
        await clickVisible('#finder-results a[href*="#Name"]'); await ready('/pool/edit');
        await check(`by('Name').value==='02 Tari / 备用' && by('Coin').value==='xtmrx'`);
    }
    await openKeys(); await query('备用 矿机列表'); await clickVisible('#finder-results a'); await ready('/pool/worker'); await check(`document.querySelector('.library-toolbar h2').textContent.includes('02 Tari / 备用')`);
    await view(390); await go('/shares'); await settled();
    await clickVisible('[data-share-form="/shares/create"]');
    await check(`by('share-editor').open && shown(by('share-show-fees'))`); await noOverflow('mobile share dialog'); await shot('390-share-switch');
    await clickVisible('[data-close]');
    await ev(`void resultToast(true,'手机端提示消息')`);
    await until(()=>ev(`document.querySelector('.result-toast.tone-normal .toast-text')?.textContent==='手机端提示消息'`),'mobile toast');
    await check(`(()=>{const r=document.querySelector('.result-toast').getBoundingClientRect();return r.left>=0 && r.right<=innerWidth && r.top>=50 && r.height<120})()`);
    await noOverflow('mobile toast'); await shot('390-toast'); await toastGone();
    await view(1440); await go(edit); await settled(); await noOverflow('desktop editor');
    // A saved override keeps its input; an inheriting address shows only the switch.
    await check(`by('upInheritUA').checked && getComputedStyle(by('upUAFields')).visibility==='hidden' && !by('prlInheritUA').checked && getComputedStyle(by('prlUAFields')).visibility!=='hidden' && by('prlUA').value==='East/2'`);
    await shot('desktop-pool-settings');
    assert.deepEqual(errors,[]); assert.deepEqual(posts,[]);
    console.log('PASS: classic desktop/mobile dashboard, drawer, finder, feature and configured-pool deep links, keyboard, empty state, protected index, visible field targets and unbranded pre-login pages; switch-styled share toggles; 1440/390/320px.');
};
