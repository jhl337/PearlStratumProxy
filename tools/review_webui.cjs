// Layout-only review in test_webui's disposable fixture. Do not change pool state or account settings.
const assert = require('node:assert/strict');

module.exports = async function review({base, view, go, ready, send, ev, shot, signIn, oldPass, clickVisible, modal, until, noOverflow, check, errors}) {
    const widths = [1440, 390, 320];
    for (const width of widths) { await view(width); await noOverflow('login'); await shot(width+'-login'); }
    const cookie = await signIn(oldPass);
    const created = await fetch(base+'/shares/create', {method:'POST', headers:{Cookie:cookie}, body:new URLSearchParams({name:'123',scope:'pool:Aliases'}), redirect:'manual'});
    assert.equal(created.status,303);
    await go('/shares');
    const guest = await ev(`document.querySelector('a[href^="/s/"]').pathname`);
    const routes = ['/dashboard','/pool','/pool/create','/pool/edit/Aliases','/pool/worker/Aliases','/cfg/edit','/certificates','/shares'];
    const settled = () => ev(`document.fonts.ready.then(()=>Promise.all(document.getAnimations().filter(a=>a.effect.getTiming().iterations!==Infinity).map(a=>a.finished.catch(()=>{})))).then(()=>true)`);
    for (const width of widths) {
        await view(width);
        for (const route of routes) {
            await go(route); await settled(); await noOverflow(route+' @'+width);
            await check(`document.querySelector('.rail-link[aria-current]')?.pathname === ${JSON.stringify(route.startsWith('/pool') ? '/pool' : route)}`);
            await shot(width+'-'+route.slice(1).replaceAll('/','-'));
            if (route === '/pool') {
                await check(`!!document.querySelector('.library-toolbar a[href="/pool/create"]') && new Set([...tile('Aliases').querySelectorAll('.btn')].map(n=>Math.round(n.getBoundingClientRect().top))).size===${width<576?2:1}`);
                await ev(`action('Aliases','停止监听').click()`); await modal('停止监听');
                await clickVisible('.swal2-cancel'); await until(()=>ev('!Swal.isVisible()'),'cancel stop');
            }
            if (route.startsWith('/pool/worker/')) {
                await check(`shown(by('worker-empty')) && !shown(by('worker-list'))`);
                await ev(`const dt=$('#miner-table').DataTable(); dt.row.add(['1','4'+'x'.repeat(94),'rig-01',1,'1 kH/s','0 / 0%','1 / 1 / 1 / 1','2026-12-03 12:00']).draw(); dt.columns.adjust().responsive.recalc(); void 0`);
                await noOverflow('worker list with long wallet'); await check(`shown(by('worker-list')) && by('worker-count').textContent==='1'`);
                if (width < 576) {
                    assert.deepEqual(await ev(`[...by('miner-table').tHead.rows[0].cells].filter(shown).map(n=>n.textContent.trim())`),['#','矿机名','算力']);
                    await clickVisible('#miner-table tbody td.dtr-control'); await check(`shown(document.querySelector('#miner-table tr.child'))`);
                    await check(`document.querySelector('#miner-table tr.child').textContent.includes('4'+'x'.repeat(94))`);
                    await noOverflow('expanded worker details');
                }
                await shot(width+'-workers-populated');
            }
        }
        await clickVisible('[data-delete-share] button'); await modal('删除分享链接'); await settled();
        // Hit-test both bottom arcs and make sure the footer cannot paint into the outline.
        await check(`(()=>{const p=Swal.getPopup(),r=p.getBoundingClientRect(),a=Swal.getActions().getBoundingClientRect();
            const inside=(x,y)=>p.contains(document.elementFromPoint(x,y));
            return r.bottom<=innerHeight && a.left>r.left+10 && a.right<r.right-10 && [r.left+1,r.right-1].every(x=>!inside(x,r.bottom-1)) && [r.left+15,r.right-15].every(x=>inside(x,r.bottom-3));})()`);
        await shot(width+'-delete-share');
        await check(`Swal.getHtmlContainer().textContent.includes('「123」') && document.activeElement===Swal.getCancelButton()`);
        await clickVisible('.swal2-cancel'); await until(()=>ev('!Swal.isVisible()'),'cancel');
        await check(`!!document.querySelector('[data-delete-share]')`);
        await send('Page.navigate',{url:base+guest}); await ready(guest); await noOverflow('public dashboard'); await shot(width+'-public');
    }
    assert.deepEqual(errors,[]);
    console.log('PASS: login, eight admin views, guest dashboard and share deletion dialog at '+widths.join('/')+'px');
};
