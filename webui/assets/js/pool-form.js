(() => {
    const el = id => document.getElementById(id)
    const form = el('pool-form')
    const value = id => el(id).value.trim()
    const checked = id => el(id).checked
    const tlsEnabled = id => value(id) === 'true'
    const routes = [...form.querySelectorAll('[data-endpoint]')].map(node => node.dataset.endpoint)
    const group = (id, active) => { el(id).hidden = !active; el(id).disabled = !active }
    const editing = form.dataset.action === 'edit'
    const autoRoutes = () => ({xmr: checked('xmrEnabled'), prl: checked('prlEnabled'), xtmrx: checked('xtmEnabled')})

    function checkAddress(input) {
        const text = input.value.trim(), listen = input.id === 'bind'
        const parts = /^(\[[^\]\s]+\]|[^:\[\]\s/\\?#@]*):(\d+)$/.exec(text)
        const valid = parts && (listen || parts[1]) && Number(parts[2]) <= 65535 && (listen || Number(parts[2]) > 0)
        input.setCustomValidity(text && !valid ? '请填写主机和有效端口，例如 127.0.0.1:7000' : '')
    }

    function refresh() {
        const coin = value('Coin'), auto = coin === 'auto'
        const active = autoRoutes()
        const primaryCoin = auto ? 'XMR' : el('Coin').selectedOptions[0].text
        el('upLegend').textContent = `${primaryCoin} 主上游`
        el('feeLegend').textContent = `${primaryCoin} 抽水上游`
        el('feeCustom').labels[0].querySelector('.switch-label').textContent = `指定 ${primaryCoin} 抽水上游`
        group('autoSwitches', auto)
        group('upFields', !auto || active.xmr)
        group('prlFields', auto && active.prl)
        group('xtmFields', auto && active.xtmrx)
        const missing = auto && !Object.values(active).some(Boolean)
        el('prlEnabled').setCustomValidity(missing ? el('autoRoutesError').textContent : '')
        if (!missing) el('autoRoutesError').hidden = true
        for (const id of ['fee', 'feePrl', 'feeXtm']) group(id + 'Fields', checked(id + 'Custom'))
        for (const id of routes) {
            // The UA field keeps its slot while inheritance hides it, so the address never resizes.
            if (inherits(id)) {
                const inherit = checked(id + 'InheritUA'), ua = el(id + 'UAFields')
                ua.disabled = inherit
                ua.classList.toggle('ua-empty', inherit)
            }
            group(id + 'ProxyFields', checked(id + 'ProxyEnabled'))
            group(id + 'TLSFields', tlsEnabled(id + 'TLS'))
            group(id + 'PinFields', tlsEnabled(id + 'TLS') && checked(id + 'PinEnabled'))
        }
        group('certFields', tlsEnabled('listenTLS'))
        if (el('legacyCertFiles')) group('legacyCertFiles', value('certificateId') === 'legacy')
        const choice = el('certificateId').selectedOptions[0]
        el('selectedCertInfo').textContent = choice?.dataset.detail || ''
        el('certificateId').setCustomValidity(choice?.disabled ? '请更换有效的监听证书' : '')
        group('camFields', checked('camEnable'))
        group('camPageFields', value('camMode') === 'page')
        group('camRedirectFields', value('camMode') === 'redirect')
        group('feePasswordFields', value('feePasswordMode') === 'fixed')
        el('feeMatchDiff').disabled = value('feePasswordMode') !== 'auto'
        el('feeWallet').required = Number(value('feePct')) > 0
        el('feePassword').disabled = checked('feeEmptyPassword')
        el('camRedirect').setCustomValidity(value('camRedirect') && !/^https?:\/\//i.test(value('camRedirect')) ? '请填写 HTTP 或 HTTPS 网址' : '')
    }

    // Fee addresses always announce their configured agent; only main addresses may inherit.
    const inherits = id => !id.startsWith('fee')
    function endpoint(id) {
        const tls = tlsEnabled(id + 'TLS'), inherit = inherits(id) && checked(id + 'InheritUA')
        return {address: value(id + 'Address'), userAgent: inherit ? '' : value(id + 'UA'),
            ...(inherits(id) ? {inheritAgent: inherit} : {}), tls,
            proxy: checked(id + 'ProxyEnabled') ? value(id + 'Proxy') : '',
            fingerprint: tls && checked(id + 'PinEnabled') ? value(id + 'Pin') : '',
            tlsProfile: tls ? value(id + 'Profile') : ''}
    }

    form.addEventListener('change', refresh)
    el('refreshCerts').addEventListener('click', async () => {
        const select=el('certificateId'), status=el('certRefreshStatus'), before=select.value
        try {
            const r=await fetch('/api/v1/certificates',{cache:'no-store'}); if (r.status===401) { location.replace('/login');return }; if (!r.ok) throw Error()
            const entries=await r.json(), legacy=select.querySelector('option[value="legacy"]')
            select.replaceChildren(new Option('请选择证书',''))
            for (const c of entries) {
                const opt = new Option(`${c.Name} · ${c.ID.slice(0,8)}`, c.ID)
                opt.dataset.detail = `${c.Hosts} · ${c.Usable ? '到期：'+c.Expires : c.Status}`
                opt.disabled = !c.Usable; select.add(opt)
            }
            if (legacy) select.add(legacy); select.value=before; if (!select.value) select.value=''; refresh();status.textContent='已刷新'
        } catch {status.textContent='无法刷新列表，请重试'}
    })
    const utf8 = new TextEncoder()
    for (const id of routes) {
        const input = el(id + 'UA')
        const validateUA = () => input.setCustomValidity(utf8.encode(input.value.trim()).length > 160 ? '上游 UA 最长 160 字节' : '')
        validateUA()
        input.addEventListener('input', validateUA)
    }
    for (const input of form.querySelectorAll('#bind, input[id$="Address"], input[id$="Proxy"]')) {
        checkAddress(input)
        input.addEventListener('input', () => checkAddress(input))
    }
    el('feePct').addEventListener('input', refresh)
    el('camRedirect').addEventListener('input', refresh)
    refresh()
    // Check the route group first, then let the browser report any invalid active field.
    form.noValidate = true
    form.addEventListener('submit', event => {
        event.preventDefault()
        if (el('prlEnabled').validity.customError) {
            el('autoRoutesError').hidden = false
            el('autoSwitches').scrollIntoView({block:'center'})
            el('prlEnabled').focus({preventScroll:true})
            return
        }
        if (!form.reportValidity()) return
        const auto = value('Coin') === 'auto'
        const fixed = value('feePasswordMode') === 'fixed'
        const usePassword = fixed && !checked('feeEmptyPassword')
        const cam = checked('camEnable'), redirect = value('camMode') === 'redirect'
        const data = {
            name: editing ? el('Name').value : value('Name'), coin: value('Coin'),
            upstream: endpoint('up'), prlUpstream: auto ? endpoint('prl') : {}, xtmrxUpstream: auto ? endpoint('xtm') : {},
            cycleSeconds: Number(value('cycle')),
            keepFeePassword: editing && usePassword && !el('feePassword').value,
            fee: {pct: Number(value('feePct')), wallet: value('feeWallet'), namePrefix: value('feeNamePrefix'),
                passwordMode: value('feePasswordMode'), password: usePassword ? el('feePassword').value : '',
                matchDifficulty: checked('feeMatchDiff'), upstream: checked('feeCustom') ? endpoint('fee') : {}},
            connection: {bind: value('bind'), tls: {enable: tlsEnabled('listenTLS'), ...(value('certificateId')==='legacy'
                ? {cert:value('certFile'),key:value('keyFile')} : tlsEnabled('listenTLS') ? {certificateId:value('certificateId')} : {})},
                camouflage: {enable: cam, body: cam && !redirect ? el('camBody').value : '', redirect: cam && redirect ? value('camRedirect') : ''}}
        }
        if (auto) {
            data.autoRoutes = autoRoutes()
            for (const [key,id] of [['prlUpstream','feePrl'],['xtmrxUpstream','feeXtm']]) {
                if (checked(id+'Custom')) data.fee[key] = endpoint(id)
            }
        }
        if (editing) Api.Action.Pool.EditPool(data)
        else Api.Action.Pool.CreatePool(data)
    })
})()
