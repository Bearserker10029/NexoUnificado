// El usuario llega ya identificado desde /voip-sso/entrar (login_hint): aquí no
// se edita y se ofrece volver a esa página para cambiar de cuenta.
(() => {
  const start = () => {
    const username = document.getElementById('username');
    if (username && username.value && username.type !== 'hidden') {
      username.readOnly = true;
      document.getElementById('password')?.focus();
    }
    const form = document.querySelector('#kc-form-login, #kc-otp-login-form, #kc-passwd-update-form, #kc-totp-settings-form');
    if (!form) return;
    const back = document.createElement('a');
    back.href = '/voip-sso/entrar';
    back.className = 'nexo-back';
    back.textContent = '← Volver';
    form.after(back);
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true });
  else start();
})();
