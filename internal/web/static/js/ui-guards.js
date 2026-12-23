// Обработчики по data-атрибутам вместо инлайновых on* в разметке: CSP
// страниц разрешает скрипты только свои и инлайновые блоки с nonce, поэтому
// атрибуты onclick/onsubmit/onerror браузер в такой политике не выполняет.
//
//   data-confirm="текст"     форма или кнопка: спросить подтверждение
//   data-autosubmit          select или поле файла: отправить форму при смене
//   data-fallback-src="..."  картинка: подменить адрес при ошибке загрузки
(() => {
  'use strict';

  const confirmText = (el) => (el && el.dataset ? el.dataset.confirm : '');

  // Подтверждение отправки формы.
  document.addEventListener('submit', (event) => {
    const form = event.target;
    const text = confirmText(form);
    if (text && !window.confirm(text)) {
      event.preventDefault();
      event.stopPropagation();
    }
  }, true);

  // Подтверждение на кнопке (formaction, ссылка). Форму не трогаем: у неё
  // свой обработчик выше, иначе спросили бы дважды.
  document.addEventListener('click', (event) => {
    const el = event.target instanceof Element ? event.target.closest('[data-confirm]') : null;
    if (!el || el.tagName === 'FORM') return;
    const text = confirmText(el);
    if (text && !window.confirm(text)) {
      event.preventDefault();
      event.stopPropagation();
    }
  }, true);

  // Автоотправка формы при смене значения (выбор языка, роли, аватар).
  document.addEventListener('change', (event) => {
    const el = event.target;
    if (el && el.dataset && el.dataset.autosubmit !== undefined && el.form) {
      el.form.submit();
    }
  });

  // Запасная картинка обложки: событие error не всплывает, поэтому ловим
  // его на фазе перехвата.
  document.addEventListener('error', (event) => {
    const img = event.target;
    if (!img || img.tagName !== 'IMG' || !img.dataset) return;
    const fallback = img.dataset.fallbackSrc;
    if (!fallback || img.dataset.fallbackDone) return;
    img.dataset.fallbackDone = '1';
    img.src = fallback;
  }, true);
})();
