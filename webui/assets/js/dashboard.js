(() => {
    let live = document.getElementById('dashboard-live'), loaded = performance.now(), busy = false;
    const groups = root => [...root.querySelectorAll('[data-pool]')];
    function expand(group, open) {
        const button = group.querySelector('.detail-toggle');
        group.querySelector('.pool-details').hidden = !open;
        button.setAttribute('aria-expanded', String(open));
        button.hidden = false;
    }
    document.addEventListener('click', e => {
        const b = e.target.closest('.detail-toggle');
        if (b && live.contains(b)) expand(b.closest('[data-pool]'), b.getAttribute('aria-expanded') !== 'true');
    });
    function tick() {
        const el = live.querySelector('#time-from-start');
        const sec = Number(el.dataset.elapsed) + Math.floor((performance.now() - loaded) / 1000);
        const days = Math.floor(sec / 86400);
        const clock = [Math.floor(sec / 3600) % 24, Math.floor(sec / 60) % 60, sec % 60];
        el.textContent = (days ? days + ' 天 ' : '') + clock.map(n => String(n).padStart(2, '0')).join(':');
    }
    function prepare(root, open) {
        for (const g of groups(root)) expand(g, open.has(g.dataset.pool));
    }
    async function refresh() {
        if (busy || document.hidden) return;
        busy = true;
        const controller = new AbortController(), timeout = setTimeout(() => controller.abort(), 9000);
        try {
            const res = await fetch('/api/v1/dashboard', {cache:'no-store', credentials:'same-origin', signal:controller.signal});
            if (res.status === 401) { location.replace('/login'); return; }
            if (!res.ok || res.redirected) throw Error('snapshot');
            const tpl = document.createElement('template');
            tpl.innerHTML = await res.text();
            const next = tpl.content.firstElementChild;
            if (next?.id !== 'dashboard-live' || !next.querySelector('#dashboard-updated')?.dateTime || !next.querySelector('#time-from-start')) throw Error('incomplete');
            // Read interaction state after the network wait: the user may have
            // opened a different row while this request was in flight.
            const open = new Set(groups(live).filter(g => !g.querySelector('.pool-details').hidden).map(g => g.dataset.pool));
            prepare(next, open);
            const active = document.activeElement;
            let focus;
            if (live.contains(active) && active.matches('a,button')) {
                const pool = active.closest('[data-pool]')?.dataset.pool;
                focus = [...next.querySelectorAll('a,button')].find(n => n.closest('[data-pool]')?.dataset.pool === pool &&
                    n.tagName === active.tagName && n.getAttribute('href') === active.getAttribute('href') && n.textContent === active.textContent);
            }
            live.replaceWith(next);
            live = next; loaded = performance.now(); tick();
            focus?.focus({preventScroll:true});
        } catch {
            live.querySelector('#dashboard-refresh').textContent = '刷新失败，保留上次读数';
        } finally { clearTimeout(timeout); busy = false; }
    }
    prepare(live, new Set()); tick();
    setInterval(tick, 1000);
    setInterval(refresh, 10000);
    document.addEventListener('visibilitychange', () => { if (!document.hidden) refresh(); });
})();
