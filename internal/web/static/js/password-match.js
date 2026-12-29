// Подсветка поля повторного пароля, пока пароли не совпадают.
// Работает для форм с атрибутом data-password-match и полями password/password2.
(function () {
  const forms = document.querySelectorAll('form[data-password-match]');
  forms.forEach(function (form) {
    const first = form.querySelector('input[name="password"]');
    const second = form.querySelector('input[name="password2"]');
    if (!first || !second) return;
    const status = form.querySelector('.password-match-status');

    function update() {
      const filled = second.value !== '';
      const mismatch = filled && first.value !== second.value;
      second.classList.toggle('password-mismatch', mismatch);
      second.setAttribute('aria-invalid', mismatch ? 'true' : 'false');
      if (status) {
        const match = !mismatch && first.value !== '' && first.value === second.value;
        status.textContent = mismatch
          ? (status.dataset.mismatchText || '')
          : match ? (status.dataset.matchText || '') : '';
        status.classList.toggle('is-error', mismatch);
        status.classList.toggle('is-match', match);
      }
    }

    first.addEventListener('input', update);
    second.addEventListener('input', update);
    window.addEventListener('pageshow', update);
    update();
  });
})();
