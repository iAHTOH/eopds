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

  // Подсказки-вопросики: сдвигаем всплывающую плашку в пределах экрана,
  // чтобы на узких страницах она не обрезалась слева или справа.
  function placeTip(btn) {
    if (!btn || !btn.dataset) return;
    btn.classList.add('is-open');
    const tipWidth = parseFloat(getComputedStyle(btn, '::after').width) || 0;
    if (!tipWidth) return;
    const rect = btn.getBoundingClientRect();
    const margin = 12;
    const center = rect.left + rect.width / 2;
    const viewWidth = document.documentElement.clientWidth || window.innerWidth;
    const minCenter = margin + tipWidth / 2;
    const maxCenter = viewWidth - margin - tipWidth / 2;
    const target = Math.max(minCenter, Math.min(center, maxCenter));
    btn.style.setProperty('--tip-shift', (target - center).toFixed(1) + 'px');
  }

  function hideTip(btn, force) {
    if (!btn || (!force && btn.dataset && btn.dataset.pinned === '1')) return;
    if (btn.dataset) delete btn.dataset.pinned;
    btn.classList.remove('is-open');
    btn.style.removeProperty('--tip-shift');
  }

  function closeAllTips(except) {
    document.querySelectorAll('.help-tip.is-open').forEach((el) => {
      if (el !== except) hideTip(el, true);
    });
  }

  document.addEventListener('pointerover', (event) => {
    const btn = event.target instanceof Element ? event.target.closest('.help-tip') : null;
    if (btn) placeTip(btn);
  }, true);
  document.addEventListener('pointerout', (event) => {
    const btn = event.target instanceof Element ? event.target.closest('.help-tip') : null;
    if (btn) hideTip(btn);
  }, true);
  document.addEventListener('focusin', (event) => {
    const btn = event.target instanceof Element ? event.target.closest('.help-tip') : null;
    if (btn) placeTip(btn);
  });
  document.addEventListener('focusout', (event) => {
    const btn = event.target instanceof Element ? event.target.closest('.help-tip') : null;
    if (btn) hideTip(btn);
  });

  // На тач-устройствах наведения нет: подсказка открывается нажатием.
  document.addEventListener('click', (event) => {
    const btn = event.target instanceof Element ? event.target.closest('.help-tip') : null;
    if (btn) {
      event.preventDefault();
      const pinned = btn.dataset.pinned === '1';
      closeAllTips(btn);
      if (pinned) {
        hideTip(btn, true);
      } else {
        btn.dataset.pinned = '1';
        placeTip(btn);
      }
      return;
    }
    closeAllTips(null);
  });
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') closeAllTips(null);
  });

  // Выпадающие списки скачивания в карточке книги: закрытие по клику вне и Esc.
  document.addEventListener('click', (event) => {
    document.querySelectorAll('details.download-menu[open]').forEach((menu) => {
      if (!menu.contains(event.target)) menu.open = false;
    });
  });
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    document.querySelectorAll('details.download-menu[open]').forEach((menu) => { menu.open = false; });
  });
})();
