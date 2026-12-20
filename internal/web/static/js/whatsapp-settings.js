(function () {
  const state = document.getElementById('whatsapp-state');
  if (!state) return;
  const number = document.getElementById('whatsapp-number');
  const qr = document.getElementById('whatsapp-qr');
  const pair = document.getElementById('whatsapp-pair');
  const logout = document.getElementById('whatsapp-logout');

  async function refresh() {
    try {
      const response = await fetch('/settings/whatsapp/status');
      if (!response.ok) return;
      const status = await response.json();
      const label = state.dataset[status.state];
      if (state.textContent !== label) state.textContent = label;
      const phone = status.number ? '+' + status.number : '';
      if (number.textContent !== phone) number.textContent = phone;
      qr.hidden = status.state !== 'qr';
      if (qr.hidden) {
        qr.removeAttribute('src');
      } else {
        const src = '/settings/whatsapp/qr?v=' + encodeURIComponent(status.revision);
        if (qr.getAttribute('src') !== src) qr.setAttribute('src', src);
      }
      pair.hidden = status.state !== 'off' && status.state !== 'error';
      logout.hidden = !pair.hidden;
    } catch {
      // The next check refreshes the state after a temporary network outage.
    } finally {
      setTimeout(refresh, 2000);
    }
  }
  setTimeout(refresh, 1000);
})();
