// Кнопки «Проверить ресурсы» и «Проверить синтез» в разделе «Озвучка».
//
// Оба запроса идут на сервер: он сам опрашивает Piper и возвращает готовые
// строки отчёта (подписи уже переведены), а здесь остаётся только вывести
// их в таблицу, заполнить подсказку голосов и включить прослушивание.
(function () {
  const form = document.getElementById('speech-form');
  if (!form) return;
  const urlInput = document.getElementById('speech-url');
  const voiceInput = document.getElementById('speech-voice');
  const scaleInput = document.getElementById('speech-scale');
  const voicesList = document.getElementById('speech-voices');
  const result = document.getElementById('speech-result');
  const rowsBox = document.getElementById('speech-rows');
  const errorBox = document.getElementById('speech-error');
  const audio = document.getElementById('speech-audio');
  const checkBtn = document.getElementById('speech-check');
  const testBtn = document.getElementById('speech-test');
  const csrf = form.querySelector('input[name="_csrf"]');

  function body(extra) {
    const data = new URLSearchParams();
    if (csrf) data.set('_csrf', csrf.value);
    data.set('url', (urlInput.value || '').trim());
    if (extra) {
      for (const key in extra) {
        if (extra[key] !== undefined && extra[key] !== '') data.set(key, extra[key]);
      }
    }
    return data.toString();
  }

  async function post(path, payload) {
    const response = await fetch(path, {
      method: 'POST',
      credentials: 'same-origin',
      headers: {
        'Accept': 'application/json',
        'Content-Type': 'application/x-www-form-urlencoded',
        'X-CSRF-Token': csrf ? csrf.value : '',
      },
      body: payload,
    });
    if (!response.ok) throw new Error('HTTP ' + response.status);
    return response.json();
  }

  function reset() {
    result.hidden = false;
    rowsBox.replaceChildren();
    errorBox.hidden = true;
    errorBox.textContent = '';
    audio.hidden = true;
    audio.removeAttribute('src');
  }

  function showError(text) {
    errorBox.textContent = text || '';
    errorBox.hidden = !text;
  }

  function addRow(row) {
    const tr = document.createElement('tr');
    const th = document.createElement('th');
    th.textContent = row.label || '';
    const td = document.createElement('td');
    td.textContent = row.value || '';
    if (row.note) {
      const note = document.createElement('div');
      note.className = 'muted small';
      note.textContent = row.note;
      td.append(note);
    }
    tr.append(th, td);
    rowsBox.append(tr);
  }

  // Подпись голоса в списке: идентификатор и, если известны, качество и язык.
  function voiceLabel(voice) {
    const parts = [];
    if (voice.quality) parts.push(voice.quality);
    if (voice.language) parts.push(voice.language);
    return parts.length ? voice.id + ' (' + parts.join(', ') + ')' : voice.id;
  }

  function fillVoices(voices) {
    const list = voices || [];
    if (voicesList) {
      voicesList.replaceChildren();
      list.forEach(function (voice) {
        const option = document.createElement('option');
        option.value = voice.id;
        option.label = voiceLabel(voice);
        voicesList.append(option);
      });
    }
    // Если голос выбирается списком, после успешной проверки обновляем и его:
    // адрес Piper могли ввести только что, до сохранения.
    if (voiceInput && voiceInput.tagName === 'SELECT' && list.length) {
      const current = voiceInput.value;
      const first = voiceInput.options[0];
      const defaultLabel = first ? first.textContent : '';
      const def = document.createElement('option');
      def.value = '';
      def.textContent = defaultLabel;
      voiceInput.replaceChildren(def);
      list.forEach(function (voice) {
        const option = document.createElement('option');
        option.value = voice.id;
        option.textContent = voiceLabel(voice);
        voiceInput.append(option);
      });
      voiceInput.value = current;
      if (voiceInput.value !== current) voiceInput.value = '';
    }
  }

  // Пока идёт запрос, кнопка заблокирована, а подпись меняется на «Проверяю…».
  async function withBusy(button, action) {
    const label = button.textContent;
    button.disabled = true;
    if (button.dataset.busy) button.textContent = button.dataset.busy;
    try {
      await action();
    } catch (err) {
      reset();
      showError(String(err && err.message ? err.message : err));
    } finally {
      button.disabled = false;
      button.textContent = label;
    }
  }

  checkBtn.addEventListener('click', function () {
    withBusy(checkBtn, async function () {
      reset();
      const data = await post('/settings/speech/check', body());
      (data.rows || []).forEach(addRow);
      fillVoices(data.voices);
      if (data.error) showError(data.error);
    });
  });

  testBtn.addEventListener('click', function () {
    withBusy(testBtn, async function () {
      reset();
      const data = await post('/settings/speech/test', body({
        voice: (voiceInput.value || '').trim(),
        length_scale: (scaleInput.value || '').trim(),
      }));
      if (!data.ok) {
        showError(data.error || '');
        return;
      }
      (data.rows || []).forEach(addRow);
      if (data.audio) {
        audio.src = data.audio;
        audio.hidden = false;
        try { await audio.play(); } catch (e) { /* браузер попросит нажать Play */ }
      }
    });
  });
})();
