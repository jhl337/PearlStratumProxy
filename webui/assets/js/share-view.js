(() => {
    let live = document.getElementById('share-live'), busy = false;
    const status = document.getElementById('share-status');
    async function refresh() {
        if (!live || busy || document.hidden) return;
        busy = true;
        const controller = new AbortController(), timer = setTimeout(() => controller.abort(), 9000);
        try {
            const res = await fetch(location.pathname.replace(/\/$/, '') + '/live', {
                credentials: 'omit', cache: 'no-store', redirect: 'error', signal: controller.signal
            });
            if (res.status === 404 || res.status === 403) {
                live.remove(); live = null; clearInterval(interval);
                status.textContent = '只读链接无效或已停用'; return;
            }
            if (!res.ok) throw Error();
            const t = document.createElement('template'); t.innerHTML = await res.text();
            const next = t.content.firstElementChild;
            if (next?.id !== 'share-live') throw Error();
            live.replaceWith(next); live = next; status.textContent = '';
        } catch { status.textContent = '刷新失败，保留上次读数'; }
        finally { clearTimeout(timer); busy = false; }
    }
    const interval = setInterval(refresh, 10000);
    document.addEventListener('visibilitychange', refresh);
    window.addEventListener('pageshow', event => { if (event.persisted) refresh(); });
})();
