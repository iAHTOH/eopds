// Раздел «Настройки → Резервное копирование»: ход фоновой операции.
// Копирование, проверка целостности и досчёт ключей идут в фоне; страница
// опрашивает /settings/backup/status и по завершении перезагружается, чтобы
// обновить список томов и счётчики (они отрисованы на сервере).
(function () {
  const box = document.getElementById('bk-progress');
  if (!box) return;
  const text = document.getElementById('bk-progress-text');
  const bar = document.getElementById('bk-progress-bar');
  const pollMS = Math.max(500, parseInt(box.dataset.poll || '1500', 10) || 1500);
  const labels = box.dataset;
  const num = new Intl.NumberFormat(document.documentElement.lang || undefined);
  let wasRunning = !box.hidden;
  let timer = null;

  function label(kind) {
    if (kind === 'verify') return labels.textVerify;
    if (kind === 'keys') return labels.textKeys;
    return labels.textCopy;
  }

  function render(st) {
    if (st.running) {
      wasRunning = true;
      box.hidden = false;
      let line = label(st.kind);
      if (st.total > 0) {
        line += ' ' + num.format(st.done) + ' / ' + num.format(st.total);
        bar.hidden = false;
        bar.value = Math.floor(Math.min(100, 100 * st.done / st.total));
      } else if (st.done > 0) {
        line += ' ' + num.format(st.done);
        bar.hidden = true;
      } else {
        bar.hidden = true;
      }
      text.textContent = line;
      return;
    }
    if (wasRunning) {
      // Операция только что завершилась: показываем ход и перезагружаем
      // страницу, чтобы обновились таблица томов и счётчики.
      text.textContent = labels.textReload;
      bar.hidden = true;
      wasRunning = false;
      clearTimeout(timer);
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
