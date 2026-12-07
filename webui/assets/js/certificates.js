(() => {
    for (const button of document.querySelectorAll('[data-open]')) button.addEventListener('click', () => {
        const dialog=document.getElementById(button.dataset.open), form=dialog.querySelector('form'); form.reset(); form.dataset.id=button.dataset.id||'';
        form.elements.name.value=button.dataset.name||''; form.querySelector('[role="status"]').textContent=''; dialog.showModal(); form.elements.name.focus();
    });
    for (const dialog of document.querySelectorAll('.library-dialog')) {
        const form=dialog.querySelector('form'), submit=form.querySelector('[type="submit"]'), cancel=form.querySelector('[data-close]'), status=form.querySelector('[role="status"]');
        cancel.addEventListener('click',()=>dialog.close()); dialog.addEventListener('cancel',e=>{if(submit.disabled)e.preventDefault()});
        form.addEventListener('submit', async e => {
            e.preventDefault(); if(submit.disabled)return; const kind=form.dataset.kind, req={name:form.elements.name.value.trim()};
            submit.disabled=cancel.disabled=true;status.textContent='正在保存…';
            try {
                if(kind==='rename')req.id=form.dataset.id;
                if(kind==='generate'){req.hosts=form.elements.hosts.value;req.days=form.elements.days.valueAsNumber}
                if(kind==='import')for(const k of ['cert','key']){const f=form.elements[k].files[0];if(f.size>96*1024)throw Error('每个 PEM 文件最多 96 KiB');req[k]=await f.text()}
                const r=await fetch('/api/v1/certificates/'+kind,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(req)});
                if(r.status===401){location.replace('/login');return} const result=await r.json();if(!result.Result)throw Error(result.Msg||'保存失败');dialog.close();location.reload();
            } catch(err){status.textContent=err.message||'无法连接管理后台'} finally{submit.disabled=cancel.disabled=false}
        });
    }
    for(const b of document.querySelectorAll('[data-remove]')) b.addEventListener('click',()=>CallAPI({title:'删除监听证书',section:'证书管理',symbol:'trash',tone:'danger',action:'删除证书',text:`将移除「${b.dataset.name}」和对应私钥。`},{Url:'/api/v1/certificates/delete',Method:'POST'},{id:b.dataset.remove,json:true},true));
})();
