let Api = {
    Action: {
        Pool: {
            CreatePool: function (form) {
                form.json = true
                CallAPI({
                    title: "创建矿池",
                    symbol: 'plus', action: '创建', text: `添加矿池「${form.name}」并保存配置。`,
                }, {
                    Url: "/api/v1/pool/create",
                    Method: "POST"
                }, form, "/pool")
            },
            EditPool: function (form) {
                form.json = true
                CallAPI({
                    title: "修改矿池",
                    text: `保存后将重启「${form.name}」，已连接的矿机需要重新连接。`,
                    symbol: 'rotate', action: '保存并重启',
                }, {
                    Url: "/api/v1/pool/edit",
                    Method: "POST"
                }, form, "/pool")
            },
            Delete: function (name) {
                CallAPI({
                    title: "永久删除矿池",
                    symbol: 'trash', tone: 'danger', action: '永久删除',
                    text: `删除「${name}」及其配置。此操作无法撤销。`,
                }, {
                    Url: "/api/v1/pool/delete/" + name,
                    Method: "POST"
                }, {}, true)
            },
            Power: function (name, action) {
                if (action === "start") {
                    CallAPI({
                        title: "启动监听",
                        symbol: 'play', action: '启动监听', text: `启动「${name}」并开始接收矿机连接。`,
                    }, {
                        Url: "/api/v1/pool/power/start/" + name,
                        Method: "POST"
                    }, {}, true)
                }

                if (action === "stop") {
                    CallAPI({
                        title: "停止监听",
                        symbol: 'stop', tone: 'danger', action: '停止监听',
                        text: `停止「${name}」的监听会断开当前矿机连接。配置将保留。`,
                    }, {
                        Url: "/api/v1/pool/power/stop/" + name,
                        Method: "POST"
                    }, {}, true)
                }
            },
        },
        Cfg: {
            AuthEdit: function (form) {
                form.json = true
                CallAPI({
                    title: "修改管理员认证信息",
                    section: '账户设置', symbol: 'key', action: '保存修改',
                    text: (form.passwd ? '将更新管理密码。' : '将保留当前管理密码。') + (form.tokenTTLMinutes ? `令牌有效期：${form.tokenTTLMinutes} 分钟。` : '令牌有效期：不限时。'),
                }, {
                    Url: "/api/v1/cfg/auth",
                    Method: "POST"
                }, form, true)
            }
        }
    }
}

// Operation results are compact corner toasts: no modal, no motion, no backdrop.
// The message is always set as text, never as markup.
function resultToast(ok, msg) {
    let stack = document.querySelector('.toast-stack');
    if (!stack) {
        stack = document.createElement('div');
        stack.className = 'toast-stack';
        document.body.append(stack);
    }
    const note = document.createElement('div');
    note.className = 'result-toast tone-' + (ok ? 'normal' : 'danger');
    note.setAttribute('role', ok ? 'status' : 'alert');
    const icon = document.createElement('span');
    icon.className = 'toast-icon';
    icon.setAttribute('aria-hidden', 'true');
    icon.innerHTML = `<i class="fas fa-${ok ? 'check' : 'exclamation'}"></i>`;
    const text = document.createElement('span');
    text.className = 'toast-text';
    text.textContent = msg || (ok ? '操作成功' : '操作失败');
    const close = document.createElement('button');
    close.type = 'button';
    close.className = 'toast-close';
    close.setAttribute('aria-label', '关闭');
    close.innerHTML = '<i class="fas fa-times" aria-hidden="true"></i>';
    note.append(icon, text, close);
    stack.append(note);
    return new Promise(resolve => {
        const timer = setTimeout(dismiss, ok ? 2600 : 5200);
        close.addEventListener('click', dismiss);
        function dismiss() {
            clearTimeout(timer);
            note.remove();
            if (!stack.childElementCount) stack.remove();
            resolve();
        }
    });
}

// The symbol and section are application constants. Names and API messages are
// rendered using SweetAlert's text fields, never its HTML option.
function actionDialog({title, text, section = '矿池管理', symbol, tone = 'normal', action}, options = {}) {
    return Swal.fire({
        titleText: title, text, icon: 'info', iconHtml: `<i class="fa-solid fa-${symbol}" aria-hidden="true"></i>`,
        customClass: {container:'action-overlay',popup:'action-dialog tone-'+tone,confirmButton:'dialog-primary',cancelButton:'dialog-secondary'},
        buttonsStyling: false, reverseButtons: true,
        confirmButtonText: action, cancelButtonText: '取消',
        willOpen: popup => { const mark = popup.querySelector('.swal2-icon'); mark.dataset.section = section; mark.setAttribute('aria-hidden','true') },
        ...options
    })
}

async function CallAPI(confirmAlert, apiInfo, data, redirect) {
    const {isConfirmed, value} = await actionDialog(confirmAlert, {
        showLoaderOnConfirm: true,
        showCancelButton: true,
        focusCancel: confirmAlert.tone === 'danger',
        preConfirm: async () => {
            try {
                return await $.ajax({url:apiInfo.Url, method:apiInfo.Method, dataType:'json', ...(data.json
                    ? {data:JSON.stringify(data), contentType:'application/json', processData:false} : {data})})
            } catch (xhr) {
                return {Result:false, Msg: xhr.status ? `请求失败（HTTP ${xhr.status}）。` : '无法连接管理服务，请检查连接后重试。'}
            }
        },
        allowOutsideClick: () => !Swal.isLoading(),
        allowEscapeKey: () => !Swal.isLoading(),
    })
    if (!isConfirmed) return
    const ok = value?.Result === true
    await resultToast(ok, value?.Msg)
    if (ok && redirect === true) document.location.reload()
    else if (ok && redirect) document.location.href = redirect
}
