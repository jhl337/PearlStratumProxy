// Focused loopback scenario used by test_webui.cjs --live-dashboard.
const assert = require('node:assert/strict');
const {once} = require('node:events');
const net = require('node:net');
const readline = require('node:readline');

module.exports = async ({base,cookie,go,view,shot,ev,clickVisible,checkBuild,noOverflow,until}) => {
    const upstream = new Set(), miners = [];
    const send = (socket, msg) => socket.write(JSON.stringify(msg)+'\n');
    const listen = async server => { server.listen(0,'127.0.0.1'); await once(server,'listening'); return server.address().port; };
    const close = server => new Promise(resolve => server.close(resolve));
    const pool = net.createServer(socket => {
        upstream.add(socket); socket.on('close',()=>upstream.delete(socket)); socket.on('error',()=>{});
        readline.createInterface({input:socket}).on('line', line => {
            const {id,method} = JSON.parse(line);
            if (method==='mining.authorize') {
                send(socket,{id,result:true,type:'v1'});
                send(socket,{method:'mining.notify',params:{job_id:'work',header:'00'}});
            } else if (method==='mining.submit') send(socket,{id,result:true,error:null});
        });
    });
    const api = async (route, data={}) => {
        const r = await fetch(base+'/api/v1/pool/'+route,{method:'POST',headers:{Cookie:cookie,'Content-Type':'application/json'},body:JSON.stringify(data)});
        const j = await r.json(); assert.ok(j.Result,JSON.stringify(j));
    };
    const worker = async (port, i) => {
        const socket = net.connect(port,'127.0.0.1'); miners.push(socket); socket.on('error',()=>{});
        const lines = readline.createInterface({input:socket})[Symbol.asyncIterator]();
        const next = async () => { const {value,done} = await lines.next(); assert.ok(!done); return JSON.parse(value); };
        await once(socket,'connect');
        send(socket,{id:1,method:'mining.authorize',params:{wallet:'fixture.rig'+i,type:'v1'}});
        assert.equal((await next()).result,true); assert.equal((await next()).method,'mining.notify');
        return async (id,hs) => {
            send(socket,{id,method:'mining.submit',params:{job_id:'work',worker:'fixture.rig'+i,hs}});
            const r=await next(); assert.equal(r.id,id); assert.equal(r.result,true);
        };
    };
    const group='[data-pool="Telemetry"]', button=group+' .detail-toggle';
    const text = () => ev(`document.querySelector('${group}').innerText`);
    const time = () => ev(`by('dashboard-updated').dateTime`);
    const changed = async old => until(async()=>old!==await time(),'scheduled snapshot');
    const show = selector => ev(`document.querySelector(${JSON.stringify(selector)}).scrollIntoView({block:'center',behavior:'instant'});true`);
    const observed = {};
    try {
        const remote=await listen(pool), probe=net.createServer(), local=await listen(probe); await close(probe);
        const settings={name:'Telemetry',coin:'auto',upstream:{address:'127.0.0.1:'+remote},prlUpstream:{address:'127.0.0.1:'+remote},connection:{bind:'127.0.0.1:'+local}};
        await api('create',settings); await api('power/start/Telemetry');
        await view(1440); await go('/dashboard'); await checkBuild(); await clickVisible(button);
        let t=await time(); assert.match(await text(),/监听中/); assert.match(await text(),/暂无数据/);
        assert.equal((await text()).match(/尚未连接/g).length,2);
        observed.beforeLogin=await text();
        const marker = await ev('window.dashboardDocument=performance.timeOrigin');
        const submit=await Promise.all(Array.from({length:10},(_,i)=>worker(local,i)));
        await Promise.all(submit.map(f=>f(2,1000)));
        // Insert an alphabetically earlier pool while the old row is expanded.
        await api('create',{...settings,name:'A0',connection:{bind:'127.0.0.1:0'}});
        await changed(t); t=await time();
        let display = await text(); assert.match(display,/pearlhash · 10 kH\/s/); assert.match(display,/10 \/ 0 \/ 0/);
        observed.afterTenReceipts=display;
        assert.match(display,/PRL · 已连接/); assert.match(display,/XMR · 尚未连接/);
        assert.equal(await ev(`document.querySelector('${button}').getAttribute('aria-expanded')`),'true');
        assert.equal(await ev('window.dashboardDocument'),marker);
        for(const width of [1440,390,320]){
            await view(width);await noOverflow('live details');
            if(width<681) await show(group+' .pool-details');
            await shot(width+'-live');
        }
        const workers=await (await fetch(base+'/pool/worker/Telemetry',{headers:{Cookie:cookie}})).text();
        assert.equal((workers.match(/pearlhash · 1 kH\/s/g)||[]).length,10);
        // Reject only snapshot fetches. No page navigation, mocked snapshot data or change to the pool.
        await ev(`window.normalFetch=window.fetch;window.fetch=(u,o)=>u==='/api/v1/dashboard'?Promise.reject(Error('fixture | unavailable')):window.normalFetch(u,o);true`);
        t=await time();
        await Promise.all(submit.map(f=>f(3,0)));
        await until(()=>ev(`by('dashboard-refresh').innerText.includes('刷新失败')`),'refresh error');
        assert.equal(await time(),t); assert.match(await text(),/pearlhash · 10 kH\/s/); assert.match(await text(),/10 \/ 0 \/ 0/);
        observed.refreshFailure={before:t,after:await time(),status:await ev(`by('dashboard-refresh').innerText`)};
        await show('#dashboard-refresh');await shot('320-offline-refresh');
        await ev('window.fetch=window.normalFetch;true'); await changed(t); t=await time();
        display=await text(); assert.match(display,/pearlhash · 0 H\/s/); assert.match(display,/20 \/ 0 \/ 0/);
        observed.afterRefreshRecovered={time:t,row:display};
        const closed=close(pool); for(const sock of upstream) sock.destroy(); await closed;
        await changed(t); display=await text(); assert.match(display,/监听中/); assert.match(display,/PRL · 连接失败/); assert.match(display,/最近错误/);
        observed.afterUpstreamLoss=display;
        assert.equal(await ev('window.dashboardDocument'),marker);
        await noOverflow('upstream error');await show(group+' .pool-details');await shot('320-upstream-error');
        return observed;
    } finally {
        for(const s of miners) s.destroy(); for(const s of upstream) s.destroy(); if(pool.listening) await close(pool);
    }
};
