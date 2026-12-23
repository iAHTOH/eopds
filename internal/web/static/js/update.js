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
  const form = document.getElementById('upd-apply-form');
  const button = document.getElementById('upd-apply-btn');
  const origin = box.dataset.origin;
  const docker = box.dataset.docker === 'true';
  const labels = box.dataset;
  const sizeFormat = new Intl.NumberFormat(document.documentElement.lang || undefined, {maximumFractionDigits: 1});

  function busy(value) {
    if (!button) return;
    button.disabled = value;
    button.classList.toggle('is-busy', value);
  }

  function show(phase, download) {
    box.hidden = false;
    bar.hidden = false;
    busy(true);
    phaseLabel.textContent = phase === 'pulling' ? labels.pulling :
      phase === 'prepared' || phase === 'done' ? labels.restarting : labels.starting;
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
      count.textContent = sizeFormat.format(current / 1048576) + ' ' + labels.mib;
    }
  }

  function stop(message) {
    box.classList.replace('alert-info', 'alert-warn');
    phaseLabel.textContent = message;
    bar.hidden = true;
    count.hidden = true;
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

  if (form) form.addEventListener('submit', () => show('starting'));
  if (!origin) return;

  const deadline = Date.now() + 12 * 60 * 1000;
  let doneAt = 0;

  function reload() {
    const url = new URL(window.location.href);
    url.searchParams.set('upd', 'applied');
    url.searchParams.set('from', origin);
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

  async function poll() {
    try {
      const health = await getJSON('/api/health');
      if (health && health.instance && health.instance !== origin) {
        if (health.status === 'ok' && await staticReady()) {
          reload();
          return;
        }
        show('prepared');
      } else if (docker && health) {
        const status = await getJSON('/api/admin/update');
        const ota = status && status.ota;
        if (ota && (!ota.origin_instance || ota.origin_instance === origin)) {
          if (ota.phase === 'failed') {
            stop(ota.message ? labels.failed + ' ' + ota.message : labels.failed);
            return;
          }
          if (ota.phase === 'done') {
            if (!doneAt) doneAt = Date.now();
            if (health.status === 'ok' && Date.now() - doneAt >= 10000) {
              stop(labels.sameContainer);
              return;
            }
          }
          show(ota.phase, ota.download);
        }
      }
    } catch (error) {
      // Requests can fail while Docker replaces the container.
    }
    if (Date.now() >= deadline) {
      stop(labels.timeout);
      return;
    }
    setTimeout(poll, 2000);
  }

  show(docker ? labels.phase : 'prepared');
  poll();
})();
