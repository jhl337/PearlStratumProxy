(() => {
    const editor = document.getElementById('share-editor');
    const form = editor.querySelector('form');
    const fields = form.elements;
    for (const button of document.querySelectorAll('[data-share-form]')) {
        button.addEventListener('click', () => {
            const {shareForm, name, scope, fees, enabled} = button.dataset;
            const editing = scope !== undefined;
            fields.scope.querySelector('[data-missing]')?.remove();
            form.reset();
            form.action = shareForm;
            fields.name.value = name || '';
            fields.scope.value = scope || '';
            // A disabled link can still refer to a removed pool. Keep that scope until explicitly changed.
            if (editing && !fields.scope.value && scope.startsWith('pool:')) {
                const option = new Option(scope.slice(5) + '（已移除）', scope, false, true);
                option.dataset.missing = '';
                fields.scope.add(option);
            }
            fields.showFees.checked = fees === 'true';
            fields.enabled.checked = enabled === 'true';
            fields.enabled.closest('.pool-switch').hidden = fields.enabled.disabled = !editing;
            editor.querySelector('h2').textContent = editing ? '编辑分享链接' : '创建分享链接';
            editor.querySelector('[type=submit]').textContent = editing ? '保存更改' : '创建链接';
            editor.showModal();
        });
    }
    editor.querySelector('[data-close]').addEventListener('click', () => editor.close());

    for (const button of document.querySelectorAll('[data-copy-share]')) {
        button.addEventListener('click', async () => {
            const record = button.closest('article');
            const url = record.querySelector('[data-share-link]').href;
            const status = record.querySelector('[role="status"]');
            const field = record.querySelector('input[readonly]');
            try {
                await navigator.clipboard.writeText(url);
            } catch {
                field.value = url; field.hidden = false;
                field.focus(); field.select();
                let copied = false;
                try { copied = document.execCommand('copy'); } catch { /* Offer manual copying below. */ }
                if (!copied) { status.textContent = '已选中完整链接，请复制'; return; }
                button.focus();
            }
            field.hidden = true;
            await resultToast(true, '链接复制成功');
        });
    }
    for (const form of document.querySelectorAll('[data-delete-share]')) {
        form.addEventListener('submit', async event => {
            event.preventDefault();
            const name = form.closest('article').querySelector('h3').textContent;
            const result = await actionDialog({section: '只读分享', symbol: 'trash', tone: 'danger',
                title: '删除分享链接', text: `删除「${name}」后，原链接将永久失效。`, action: '删除'},
                {showCancelButton: true, focusCancel: true});
            if (result.isConfirmed) form.submit();
        });
    }
})();
