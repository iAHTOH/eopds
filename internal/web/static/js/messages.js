// Без JavaScript отправка остаётся обычной формой с редиректом от сервера.
(function () {
  'use strict';

  var wrap = document.querySelector('.thread-wrap');
  if (!wrap) return;

  var url = wrap.getAttribute('data-poll');
  var list = document.getElementById('msg-items');
  var empty = document.getElementById('msg-empty');
  var scroller = document.getElementById('thread');
  var bottom = document.getElementById('bottom');
  var form = document.querySelector('.msg-form');
  var area = document.getElementById('msg-body');
  var lastId = parseInt(wrap.getAttribute('data-last') || '0', 10) || 0;

  function esc(s) {
    var d = document.createElement('div');
    d.textContent = s == null ? '' : s;
    return d.innerHTML;
  }

  function nearBottom() {
    return scroller.scrollHeight - scroller.scrollTop - scroller.clientHeight < 120;
  }

  function atBottom() {
    scroller.scrollTop = scroller.scrollHeight;
  }

  function append(m) {
    if (!list) {
      list = document.createElement('ol');
      list.className = 'msg-items';
      list.id = 'msg-items';
      scroller.insertBefore(list, bottom);
    }
    if (empty) { empty.remove(); empty = null; }
    var li = document.createElement('li');
    li.className = 'msg-item' + (m.mine ? ' msg-mine' : '');
    li.setAttribute('data-id', m.id);
    li.innerHTML =
      (m.mine ? '' : '<span class="msg-author">' + esc(m.sender_name) + '</span>') +
      '<div class="msg-bubble"><div class="msg-text">' + esc(m.body) + '</div>' +
      '<div class="msg-meta"><time datetime="' + esc(m.created_at) + '">' + esc(m.created_at) +
      '</time></div></div>';
    list.appendChild(li);
  }

  function poll() {
    fetch(url + '?after=' + lastId, {
      headers: { 'Accept': 'application/json' },
      credentials: 'same-origin'
    }).then(function (r) {
      return r.ok ? r.json() : null;
    }).then(function (d) {
      if (!d || !d.items || !d.items.length) return;
      var stick = nearBottom();
      d.items.forEach(function (m) {
        append(m);
        lastId = Math.max(lastId, m.id);
      });
      wrap.setAttribute('data-last', String(lastId));
      if (stick) atBottom();
    }).catch(function () { /* сеть недоступна — повторим через интервал */ });
  }

  if (form && area && window.fetch) {
    form.addEventListener('submit', function (e) {
      if (!area.value.trim()) { e.preventDefault(); return; }
      e.preventDefault();
      fetch(form.getAttribute('action'), {
        method: 'POST',
        body: new FormData(form),
        credentials: 'same-origin'
      }).then(function (r) {
        if (!r.ok) throw new Error('send');
        area.value = '';
        poll();
        atBottom();
      }).catch(function () {
        form.submit();
      });
    });
    area.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey) {
        e.preventDefault();
        form.dispatchEvent(new Event('submit', { cancelable: true }));
      }
    });
  }

  atBottom();
  poll();
  setInterval(poll, 5000);
})();
