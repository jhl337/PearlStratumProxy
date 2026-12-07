(() => {
    const password = document.querySelector('#login-password');
    const eye = document.querySelector('#show-password');
    const submit = document.querySelector('.auth-go');
    const update = () => { submit.disabled = !password.value; };
    password.addEventListener('input', update);
    window.addEventListener('pageshow', update);
    eye.addEventListener('click', () => {
        const show = password.type === 'password';
        password.type = show ? 'text' : 'password';
        eye.setAttribute('aria-pressed', String(show));
        eye.title = show ? '隐藏密码' : '显示密码';
        eye.setAttribute('aria-label', eye.title);
    });
    update();
})();
