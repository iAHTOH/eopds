// Раздел «Настройки → Резервное копирование»: ход фоновой операции.
// Копия, проверка и восстановление идут в фоне; страница опрашивает
// /settings/backup/status и по завершении перезагружается (список копий и
// счётчики отрисованы на сервере). После восстановления все сессии
// сброшены, поэтому вместо перезагрузки — переход на страницу входа.
(function () {
  const box = document.getElementById('bk-progress');
  if (!box) return;
  const text = document.getElementById('bk-progress-text');
  const bar = document.getElementById('bk-progress-bar');
  const pollMS = Math.max(500, parseInt(box.dataset.poll || '1500', 10) || 1500);
  const labels = box.dataset;
  const loginURL = labels.loginUrl || '/login';
  const num = new Intl.NumberFormat(document.documentElement.lang || undefined);
  let wasRunning = !box.hidden;
  let timer = null;

  function label(kind) {
    if (kind === 'verify') return labels.textVerify;
    if (kind === 'restore') return labels.textRestore;
    return labels.textCopy;
  }

  function stageText(st) {
    if (st.kind !== 'restore') return '';
    if (st.done === 1) return labels.stageSafety;
    if (st.done === 2) return labels.stageData;
    if (st.done === 3) return labels.stageFiles;
    return '';
  }

  function render(st) {
    if (st.running) {
      wasRunning = true;
      box.hidden = false;
      let line = label(st.kind);
      const stage = stageText(st);
      if (stage) {
        line = stage;
      } else if (st.total > 0) {
        line += ' ' + num.format(st.done) + ' / ' + num.format(st.total);
      } else if (st.done > 0) {
        line += ' ' + num.format(st.done);
      }
      if (st.total > 0) {
        bar.hidden = false;
        bar.value = Math.floor(Math.min(100, 100 * st.done / st.total));
      } else {
        bar.hidden = true;
      }
      text.textContent = line;
      return;
    }
    if (wasRunning) {
      wasRunning = false;
      clearTimeout(timer);
      if (st.kind === 'restore' && !st.error && st.restored) {
        // Все сессии удалены вместе с базой: идём на страницу входа.
        bar.hidden = true;
        text.textContent = labels.textReload;
        setTimeout(function () { window.location.replace(loginURL); }, 800);
        return;
      }
      // Операция только что завершилась: показываем ход и перезагружаем
      // страницу, чтобы обновились таблица копий и счётчики.
      text.textContent = labels.textReload;
      bar.hidden = true;
      timer = setTimeout(function () { window.location.reload(); }, 1200);
    }
  }

  async function tick() {
    try {
      const resp = await fetch('/settings/backup/status', {cache: 'no-store', credentials: 'same-origin'});
      if (!resp.ok) return;
      render(await resp.json());
    } catch (e) {
      // разрыв связи: попробуем на следующем шаге
    }
  }

  if (wasRunning) tick();
  setInterval(tick, pollMS);
})();

// Таблица копий: «выделить все» в заголовке и кнопки «Скачать»/«Удалить»
// для выбранных. Пока ничего не выбрано, кнопки заблокированы.
(function () {
  const form = document.getElementById('bk-bulk-form');
  if (!form) return;
  const all = document.getElementById('bk-all');
  const items = Array.prototype.slice.call(form.querySelectorAll('.bk-item'));
  const buttons = Array.prototype.slice.call(form.querySelectorAll('[data-bk-need-selection]'));

  function sync() {
    const checked = items.filter(function (b) { return b.checked; }).length;
    if (all) {
      all.checked = checked > 0 && checked === items.length;
      all.indeterminate = checked > 0 && checked < items.length;
    }
    buttons.forEach(function (b) { b.disabled = checked === 0; });
  }

  if (all) {
    all.addEventListener('change', function () {
      items.forEach(function (b) { b.checked = all.checked; });
      sync();
    });
  }
  items.forEach(function (b) { b.addEventListener('change', sync); });
  sync();
})();
