(function () {
  const toggle = document.getElementById('upd-notes-toggle');
  const panel = document.getElementById('upd-notes');
  if (toggle && panel) {
    toggle.addEventListener('click', function () {
      const open = panel.classList.toggle('is-open');
      toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
      if (open) panel.scrollIntoView({block: 'nearest', behavior: 'smooth'});
    });
  }

  const box = document.getElementById('upd-restart');
  if (!box) return;
  const phaseLabel = document.getElementById('upd-phase');
  const bar = document.getElementById('upd-download');
  const count = document.getElementById('upd-download-count');
  const elapsed = document.getElementById('upd-elapsed');
  const hint = document.getElementById('upd-progress-hint');
  const form = document.getElementById('upd-apply-form');
  const button = document.getElementById('upd-apply-btn');
  const check = document.querySelector('form[action="/settings/update/check"] button');
  const docker = box.dataset.docker === 'true';
  const labels = box.dataset;
  const sizeFormat = new Intl.NumberFormat(document.documentElement.lang || undefined, {maximumFractionDigits: 1});
  let active = null;

  function busy(value) {
    if (check) check.disabled = value;
    if (!button) return;
    // Сохраняем фокус на кнопке. Повторную отправку блокирует обработчик формы.
    button.setAttribute('aria-disabled', String(value));
    button.classList.toggle('is-busy', value);
  }

  // Панель вставляется над кнопкой и сдвигает её вниз. Прокручиваем ровно
  // настолько, чтобы статус был виден целиком, не уводя фокус с кнопки.
  // Если пользователь уже прокрутил страницу с панели, не возвращаем его.
  function ensureVisible() {
    if (box.hidden) return;
    const rect = box.getBoundingClientRect();
    const topLimit = 116;
    const bottomLimit = window.innerHeight - 12;
    if (rect.bottom < topLimit || rect.top > window.innerHeight) return;
    if (rect.height > bottomLimit - topLimit || rect.top < topLimit) {
      window.scrollBy(0, rect.top - topLimit);
    } else if (rect.bottom > bottomLimit) {
      window.scrollBy(0, rect.bottom - bottomLimit);
    }
  }

  function show(phase, download) {
    const text = labels[phase] || labels.preparing;
    if (phaseLabel.textContent !== text) phaseLabel.textContent = text;
    const current = download ? download.current : 0;
    const total = download ? download.total : 0;
    count.hidden = !current;
    if (total > 0) {
      const percent = Math.floor(Math.min(100, 100 * current / total));
      bar.value = percent;
      count.textContent = percent + '%';
      count.hidden = false;
    } else {
      bar.removeAttribute('value');
      if (current) count.textContent = sizeFormat.format(current / 1048576) + ' ' + labels.mib;
    }
    ensureVisible();
  }

  function stop(message) {
    clearInterval(active.clock);
    active = null;
    box.classList.replace('alert-info', 'alert-warn');
    phaseLabel.textContent = message;
    bar.hidden = count.hidden = elapsed.hidden = hint.hidden = true;
    busy(false);
  }

  async function getJSON(path) {
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 8000);
    try {
      const response = await fetch(path, {credentials: 'same-origin', cache: 'no-store',
        headers: {'Accept': 'application/json'}, signal: controller.signal});
      return response.ok ? await response.json() : null;
    } finally {
      clearTimeout(timeout);
    }
  }

  function reload() {
    const url = new URL(window.location.href);
    url.hash = '';
    url.searchParams.set('upd', 'applied');
    url.searchParams.set('from', active.origin);
    url.searchParams.set('previous', labels.previous);
    url.searchParams.set('v', String(Date.now()));
    window.location.replace(url.toString());
  }

  // Новый процесс отвечает на /api/health раньше, чем становится видно, что
  // он отдаёт и остальные файлы. Переходим на страницу только когда новый
  // процесс отдаёт и статику: после пересоздания контейнера была страница
  // без оформления (HTML пришёл, а файлы стилей нет).
  async function staticReady() {
    const css = document.querySelector('link[rel="stylesheet"]');
    if (!css) return true;
    try {
      const response = await fetch(css.href, {method: 'HEAD', cache: 'no-store', credentials: 'same-origin'});
      return response.ok;
    } catch (error) {
      return false;
    }
  }

  async function poll(run) {
    if (active !== run) return;
    if (Date.now() >= run.deadline) {
      stop(labels.timeout);
      return;
    }
    try {
      const health = await getJSON('/api/health');
      if (active !== run) return;
      if (health && health.instance && health.instance !== run.origin) {
        show('verifying');
        if (health.status === 'ok' && await staticReady() && active === run) {
          reload();
          return;
        }
      } else if (!health) {
        show('connecting');
      } else if (docker && health) {
        const status = await getJSON('/api/admin/update');
        if (active !== run) return;
        const ota = status && status.ota;
        if (ota && ota.origin_instance === run.origin && ota.phase !== 'idle' &&
            (!ota.operation_id || ota.operation_id !== run.previousOperation)) {
          labels.operation = ota.operation_id || '';
          if (ota.phase === 'failed') {
            stop(ota.message ? labels.failed + ' ' + ota.message : labels.failed);
            return;
          }
          if (ota.phase === 'done') {
            if (!run.doneAt) run.doneAt = Date.now();
            if (health.status === 'ok' && Date.now() - run.doneAt >= 10000) {
              stop(labels.sameContainer);
              return;
            }
          }
          show(ota.phase === 'done' ? 'restarting' : ota.phase, ota.download);
        }
      }
    } catch (error) {
      if (active === run) show('connecting');
    }
    if (active === run) setTimeout(() => poll(run), 1000);
  }

  function begin(resume) {
    const started = Date.now();
    const run = {
      origin: resume ? labels.origin : labels.instance,
      previousOperation: resume ? '' : labels.operation,
      deadline: started + 12 * 60 * 1000,
    };
    active = run;
    busy(true);
    box.classList.replace('alert-warn', 'alert-info');
    box.hidden = bar.hidden = elapsed.hidden = hint.hidden = false;
    show(resume ? (docker ? labels.phase : 'restarting') : 'preparing');
    elapsed.textContent = '0:00';
    run.clock = setInterval(() => {
      const seconds = Math.floor((Date.now() - started) / 1000);
      elapsed.textContent = Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0');
    }, 1000);
    // POST может долго скачивать помощника. Не ждём его ответа для показа этапов.
    setTimeout(() => poll(run), resume ? 0 : 300);
    return run;
  }

  if (form) form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (active) return;
    const run = begin(false);
    try {
      const response = await fetch('/api/admin/update/apply', {
        method: 'POST', credentials: 'same-origin', headers: {'Accept': 'application/json'},
        body: new URLSearchParams(new FormData(form)),
      });
      if (active !== run) return;
      if (response.redirected) {
        window.location.replace(response.url);
        return;
      }
      if (!response.ok) {
        const detail = await response.json().catch(() => null);
        if (active === run) stop((detail && detail.message) || labels.failed);
      } else if (!docker) {
        show('restarting');
      }
    } catch (error) {
      // Перезапуск может оборвать сам POST. Не отправляем его повторно.
      if (active === run) show('connecting');
    }
  });

  if (labels.origin) begin(true);
})();
