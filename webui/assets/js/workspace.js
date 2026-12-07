(() => {
    let deadline;
    async function checkSession() {
        try {
            const response = await fetch('/api/v1/session', {cache:'no-store'});
            if (response.status === 401) { location.replace('/login'); return; }
            if (response.ok) {
                const {remainingMs} = await response.json(); clearTimeout(deadline);
                if (remainingMs > 0) deadline = setTimeout(checkSession, Math.min(remainingMs + 50, 2147483647));
            }
        } catch { /* A network interruption does not revoke a session. */ }
    }
    window.addEventListener('pageshow', checkSession);
    document.addEventListener('visibilitychange', () => { if (!document.hidden) checkSession(); });
    $(document).ajaxError((_, xhr) => { if (xhr.status === 401) location.replace('/login'); });
    const path = location.pathname;
    const selected = [...document.querySelectorAll('.rail-link')].find(a => path === a.pathname || path.startsWith(a.pathname + '/'));
    selected?.setAttribute('aria-current', selected.pathname === path ? 'page' : 'location');

    const fullscreen = document.querySelector('[data-widget="fullscreen"]');
    fullscreen.hidden = !document.fullscreenEnabled;
    fullscreen.addEventListener('click', async () => {
        try {
            if (document.fullscreenElement) await document.exitFullscreen();
            else await document.documentElement.requestFullscreen();
        } catch { /* Fullscreen can be denied by the embedding browser. */ }
    });
    document.addEventListener('fullscreenchange', () => fullscreen.setAttribute('aria-pressed', String(!!document.fullscreenElement)));

    const desk = document.querySelector('.desk'), rail = document.getElementById('admin-nav');
    const toggle = document.getElementById('nav-toggle'), shade = document.querySelector('.rail-shade');
    const mobile = matchMedia('(max-width: 900px)');
    function navState(open = false) {
        desk.classList.toggle('drawer-open', mobile.matches && open);
        shade.hidden = !mobile.matches || !open;
        rail.inert = mobile.matches && !open;
        toggle.setAttribute('aria-expanded', String(mobile.matches ? open : !desk.classList.contains('nav-mini')));
    }
    toggle.addEventListener('click', () => {
        if (!mobile.matches) desk.classList.toggle('nav-mini');
        navState(!desk.classList.contains('drawer-open'));
        if (mobile.matches && !rail.inert) rail.querySelector('button').focus();
    });
    shade.addEventListener('click', () => { navState(); toggle.focus(); });
    mobile.addEventListener('change', () => navState()); navState();

    const features = [
        ['仪表盘','运行状态、矿工与份额','/dashboard','dashboard 算力 运行时间'],
        ['矿池管理','查看和管理监听器','/pool','pool 列表 矿工 启停 启动监听 停止监听'],
        ['创建矿池','配置新监听与上游','/pool/create','新增矿池 添加矿池 币种 自动 路由'],
        ['证书管理','生成或导入监听证书','/certificates','TLS SSL PEM 自签证书 生成证书 导入证书 下载证书 指纹'],
        ['只读分享','创建和管理看板链接','/shares','创建分享链接 复制链接 访客 权限'],
        ['配置修改','后台登录设置','/cfg/edit','系统设置'],
        ['修改管理密码','后台登录','/cfg/edit#passwd','修改密码 password'],
        ['令牌有效期','后台登录 · 会话时长','/cfg/edit#token-ttl','token ttl 登录过期'],
        ['监听协议','新矿池 · TCP 或 SSL/TLS','/pool/create#listenTLS','连接 端口 证书'],
        ['上游设置','新矿池 · 矿池地址和 UA','/pool/create#upAddress','userAgent 地址 SOCKS5'],
        ['抽水设置','新矿池 · 比例与周期','/pool/create#feePct','fee 费用 钱包 难度 密码策略']
    ].map(([title,detail,href,terms]) => ({title,detail,href,terms}));
    const dialog = document.getElementById('page-finder'), input = document.getElementById('finder-query');
    const output = document.getElementById('finder-results'), status = document.getElementById('finder-status');
    const norm = s => s.normalize('NFKC').toLowerCase().replace(/xtm-rx/g,'xtmrx').trim();
    let poolHits = [], options = [], active = -1, request, state = '', opener;

    function select(index, scroll = false) {
        options[active]?.setAttribute('aria-selected','false'); active = index;
        if (!options[index]) { input.removeAttribute('aria-activedescendant'); return; }
        options[index].setAttribute('aria-selected','true'); input.setAttribute('aria-activedescendant',options[index].id);
        if (scroll) options[index].scrollIntoView({block:'nearest'});
    }
    function render(keep = '') {
        const q = norm(input.value), words = q.split(/\s+/).filter(Boolean);
        output.replaceChildren(); options = []; active = -1; let count = 0;
        for (const [heading, hits] of [['功能入口',features],['已配置矿池',poolHits]]) {
            const matches = hits.filter((h,i) => {
                if (!q) return h.pool ? h.title === '矿池设置' : i < 5;
                const text = norm([h.pool,h.title,h.detail,h.terms].filter(Boolean).join(' '));
                return words.every(w => text.includes(w));
            });
            if (q && hits === poolHits) {
                const rank = h => h.title === '矿池设置' ? (words.every(w => norm(h.pool).includes(w)) ? 3 : 0) : norm(h.detail).includes(q) ? 2 : 1;
                matches.sort((a,b) => rank(b) - rank(a));
            }
            if (!matches.length) continue;
            count += matches.length;
            const group = document.createElement('section'); group.setAttribute('role','group'); group.setAttribute('aria-label',heading);
            const h3 = document.createElement('h3'); h3.textContent = heading; group.append(h3);
            for (const h of matches.slice(0,30)) {
                const a = document.createElement('a'), text = document.createElement('span'), detail = document.createElement('small');
                a.href = h.href; a.id = 'find-hit-'+options.length; a.setAttribute('role','option'); a.setAttribute('aria-selected','false'); a.tabIndex = -1;
                text.textContent = h.pool ? `${h.pool} · ${h.title}` : h.title; detail.textContent = h.detail;
                a.append(text,detail); group.append(a); options.push(a);
            }
            output.append(group);
        }
        if (!count && state !== 'loading') {
            const empty = document.createElement('p'); empty.className = 'finder-empty'; empty.textContent = '没有匹配结果，请换一个关键词。'; output.append(empty);
        }
        status.textContent = state === 'error' ? '矿池设置加载失败，可重新打开搜索。' : state === 'loading' ? '正在读取矿池设置…' : count > options.length ? `共 ${count} 项，可输入更多关键词缩小范围` : `共 ${count} 项`;
        const previous = keep ? options.findIndex(a => a.href === keep) : -1;
        select(options.length ? Math.max(0,previous) : -1);
    }
    async function openFinder(trigger) {
        if (dialog.open) { input.focus(); return; }
        opener = trigger; if (desk.classList.contains('drawer-open')) { navState(); opener = toggle; }
        input.value = ''; poolHits = []; state = 'loading'; render(); dialog.showModal(); input.focus(); output.scrollTop = 0;
        request?.abort(); const controller = new AbortController(); request = controller;
        try {
            const r = await fetch('/api/v1/search/pools',{cache:'no-store',signal:controller.signal});
            if (r.status === 401) { location.replace('/login'); return; }
            if (!r.ok) throw Error();
            const hits = await r.json(); if (request !== controller) return;
            poolHits = hits; state = '';
        } catch { if (request !== controller || controller.signal.aborted) return; state = 'error'; }
        render(options[active]?.href);
    }
    document.querySelectorAll('[data-find]').forEach(b => b.addEventListener('click', () => openFinder(b)));
    dialog.addEventListener('close', () => {
        // The close event is queued; the user may already have reopened the finder.
        if (dialog.open) return;
        request?.abort(); request = null; if (document.activeElement === document.body) opener?.focus();
    });
    output.addEventListener('click', e => { if (e.target.closest('a')) dialog.close(); });
    input.addEventListener('input', () => { render(); output.scrollTop = 0; });
    input.addEventListener('keydown', e => {
        if (e.isComposing) return;
        if (e.key === 'Escape') { e.preventDefault(); dialog.close(); return; }
        if (!options.length) return;
        if (e.key === 'Enter') { e.preventDefault(); options[active]?.click(); }
        if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); select((active + (e.key === 'ArrowDown' ? 1 : -1) + options.length) % options.length,true); }
    });
    document.addEventListener('keydown', e => {
        if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k' && !e.altKey && !e.isComposing && !document.querySelector('dialog[open]:not(#page-finder),.swal2-popup')) { e.preventDefault(); openFinder(document.activeElement); }
        if (e.key === 'Escape' && desk.classList.contains('drawer-open') && !dialog.open) { navState(); toggle.focus(); }
    });
    // Pool forms reveal their route fields during initialisation. Position the
    // visible control after that step, including a switch's full-size label.
    function focusSetting() {
        const field = document.getElementById(location.hash.slice(1));
        if (!field?.matches('#pool-form :is(input,select),#admin-user input') || field.matches(':disabled')) return;
        const visible = field.closest('.pool-switch') || field;
        if (visible.getClientRects().length) { visible.scrollIntoView({block:'center'}); field.focus({preventScroll:true}); }
    }
    window.addEventListener('pageshow', focusSetting); window.addEventListener('hashchange', focusSetting);
})();
