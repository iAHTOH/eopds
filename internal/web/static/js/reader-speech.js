// Озвучка книги в читалке FB2 через Web Speech API.
//
// Голоса берутся из браузера, выбор голоса и скорости запоминается на
// устройстве. Очередь строится по абзацам: длинные абзацы режутся на
// предложения, каждое предложение — отдельная utterance, поэтому текущий
// абзац можно подсветить и подкрутить за ним читалку.
// Позже сюда добавится второй движок (серверный синтез) как ещё один вариант
// в том же плеере.

const voiceKey = 'reader:tts:voice';
const rateKey = 'reader:tts:rate';
const chunkLimit = 240; // символов в одном фрагменте

const body = document.getElementById('reader-body');
if (body) init();

function init() {
  const toggle = document.getElementById('tts-toggle');
  const stopButton = document.getElementById('tts-stop');
  const stopMenuButton = document.getElementById('tts-stop-menu');
  const menu = document.getElementById('tts-menu');
  const voiceSelect = document.getElementById('tts-voice');
  const rateSelect = document.getElementById('tts-rate');
  const message = document.getElementById('tts-message');
  const scrollBox = document.getElementById('reader-scroll');
  if (!toggle || !stopButton || !menu || !voiceSelect || !rateSelect || !message || !scrollBox) return;

  const label = toggle.querySelector('.reader-tts-label');
  const words = {
    play: toggle.dataset.play || 'Listen',
    pause: toggle.dataset.pause || 'Pause',
    resume: toggle.dataset.resume || 'Continue',
    unsupported: body.dataset.ttsUnsupported || '',
    noVoice: body.dataset.ttsNoVoice || '',
    network: body.dataset.ttsNetwork || '',
    local: body.dataset.ttsLocal || '',
  };

  if (!('speechSynthesis' in window) || typeof SpeechSynthesisUtterance !== 'function') {
    showMessage(words.unsupported);
    return;
  }

  const synth = window.speechSynthesis;
  const reduceMotion = matchMedia('(prefers-reduced-motion: reduce)');
  // Язык книги для подбора голоса; если в книге он не указан, берём язык
  // интерфейса, чтобы не читать русский текст английским голосом.
  let bookLang = normalizeLang(body.dataset.lang);
  if (!bookLang || bookLang === 'und') bookLang = normalizeLang(document.documentElement.lang);

  let voices = [];
  let voice = null;
  let rate = loadRate();
  let paragraphs = [];
  let index = 0;
  let chunkIndex = 0;
  let chunks = [];
  let utterance = null;
  let active = null;
  let state = 'idle'; // idle | speaking | paused
  let programmaticUntil = 0;

  // --- настройки, запоминаемые на устройстве ---

  function clampRate(value) {
    return Math.min(2, Math.max(0.5, value));
  }

  function loadRate() {
    let value = 1;
    try { value = Number(localStorage.getItem(rateKey)) || 1; } catch {}
    return clampRate(value);
  }

  function saveSetting(key, value) {
    try { localStorage.setItem(key, value); } catch {}
  }

  function syncRateSelect() {
    const value = String(rate);
    if (![...rateSelect.options].some(option => option.value === value)) {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = value + '×';
      rateSelect.append(option);
    }
    rateSelect.value = value;
  }

  // --- голоса браузера ---

  function normalizeLang(tag) {
    return String(tag || '').toLowerCase().replace('_', '-').split('-')[0];
  }

  // Список голосов для языка книги; локальные (не сетевая загрузка) впереди.
  function matchingVoices() {
    const all = synth.getVoices() || [];
    const list = bookLang ? all.filter(item => normalizeLang(item.lang) === bookLang) : all.slice();
    return list.sort((a, b) => {
      const local = Number(b.localService === true) - Number(a.localService === true);
      return local || String(a.lang).localeCompare(String(b.lang)) || String(a.name).localeCompare(String(b.name));
    });
  }

  function voiceValue(item) {
    return item.voiceURI || item.name;
  }

  function fillVoices() {
    voices = matchingVoices();
    voiceSelect.replaceChildren();
    for (const item of voices) {
      const option = document.createElement('option');
      option.value = voiceValue(item);
      option.textContent = item.name + ' (' + item.lang + '), ' +
        (item.localService === false ? words.network : words.local);
      voiceSelect.append(option);
    }
    if (!voices.length) {
      voiceSelect.disabled = true;
      voice = null;
      return;
    }
    voiceSelect.disabled = false;
    let saved = '';
    try { saved = localStorage.getItem(voiceKey) || ''; } catch {}
    const savedIndex = voices.findIndex(item => voiceValue(item) === saved);
    voice = voices[savedIndex >= 0 ? savedIndex : 0];
    voiceSelect.value = voiceValue(voice);
    if (message.textContent === words.noVoice) showMessage('');
  }

  // --- текст книги ---

  function collectParagraphs() {
    return Array.from(body.querySelectorAll('p, h1, h2, h3, h4, h5, h6'))
      .filter(element => element.textContent.trim().length > 0);
  }

  // Первый абзац, который читатель видит на экране: с него начинается озвучка.
  function firstVisibleIndex(list) {
    const box = scrollBox.getBoundingClientRect();
    const line = box.top + Math.min(box.height * 0.25, 120);
    for (let i = 0; i < list.length; i++) {
      const rect = list[i].getBoundingClientRect();
      if (rect.bottom > line) return i;
    }
    return 0;
  }

  // Длинный абзац делим по предложениям: синтезатор не любит очень длинные
  // фрагменты, а короткие читаются ровнее. Огромное предложение режем по словам.
  function splitSentences(text, limit) {
    const clean = String(text || '').replace(/\s+/g, ' ').trim();
    if (!clean) return [];
    if (clean.length <= limit) return [clean];
    const sentences = clean.match(/[^.!?…]+[.!?…]+[)"'»\]]*\s*|[^.!?…]+$/g) || [clean];
    const parts = [];
    let buffer = '';
    for (const sentence of sentences) {
      const s = sentence.trim();
      if (!s) continue;
      if (s.length > limit) {
        if (buffer) { parts.push(buffer); buffer = ''; }
        let line = '';
        for (const word of s.split(' ')) {
          if (line && line.length + word.length + 1 > limit) {
            parts.push(line);
            line = word;
          } else {
            line = line ? line + ' ' + word : word;
          }
        }
        if (line) parts.push(line);
        continue;
      }
      if (buffer && buffer.length + s.length + 1 > limit) {
        parts.push(buffer);
        buffer = s;
      } else {
        buffer = buffer ? buffer + ' ' + s : s;
      }
    }
    if (buffer) parts.push(buffer);
    return parts;
  }

  // --- отображение состояния ---

  function showMessage(text) {
    message.textContent = text || '';
    message.hidden = !text;
  }

  function updateToggle() {
    const word = state === 'speaking' ? words.pause : state === 'paused' ? words.resume : words.play;
    const icon = state === 'speaking' ? '⏸' : '▶';
    if (label) label.textContent = ' ' + word;
    toggle.setAttribute('aria-label', word);
    toggle.title = word;
    if (toggle.firstElementChild) toggle.firstElementChild.textContent = icon;
    stopButton.disabled = state === 'idle';
    if (stopMenuButton) stopMenuButton.disabled = state === 'idle';
    toggle.disabled = state === 'idle' && !paragraphs.length;
  }

  function markActive(element) {
    if (active && active !== element) active.classList.remove('tts-active');
    active = element;
    if (element) element.classList.add('tts-active');
  }

  function scrollToActive() {
    const element = paragraphs[index];
    if (!element) return;
    const box = scrollBox.getBoundingClientRect();
    const rect = element.getBoundingClientRect();
    if (rect.top >= box.top + 8 && rect.bottom <= box.bottom - 8) return;
    programmaticUntil = performance.now() + 1200;
    element.scrollIntoView({block: 'center', behavior: reduceMotion.matches ? 'auto' : 'smooth'});
  }

  // --- чтение ---

  function speakChunk() {
    if (state !== 'speaking') return;
    const text = chunks[chunkIndex];
    if (!text) { advance(); return; }
    const next = new SpeechSynthesisUtterance(text);
    if (voice) next.voice = voice;
    next.lang = (voice && voice.lang) || body.dataset.lang || document.documentElement.lang || '';
    next.rate = rate;
    next.onend = () => {
      if (utterance !== next || state !== 'speaking') return;
      // На Android системная пауза завершает фрагмент: не идём дальше,
      // а ждём «Продолжить», чтобы повторить текущее предложение.
      utterance = null;
      advance();
    };
    next.onerror = event => {
      if (utterance !== next) return;
      utterance = null;
      if (event.error === 'interrupted' || event.error === 'canceled') return;
      finish();
      showMessage(words.noVoice);
    };
    utterance = next;
    synth.speak(next);
  }

  function advance() {
    if (chunkIndex + 1 < chunks.length) {
      chunkIndex += 1;
      speakChunk();
      return;
    }
    while (index + 1 < paragraphs.length) {
      index += 1;
      chunkIndex = 0;
      chunks = splitSentences(paragraphs[index].textContent, chunkLimit);
      if (!chunks.length) continue;
      markActive(paragraphs[index]);
      scrollToActive();
      speakChunk();
      return;
    }
    finish();
  }

  function start() {
    if (!paragraphs.length) refreshParagraphs();
    if (!paragraphs.length) return;
    if (!voices.length) fillVoices();
    if (!voices.length) {
      showMessage(words.noVoice);
      return;
    }
    showMessage('');
    index = firstVisibleIndex(paragraphs);
    chunkIndex = 0;
    chunks = splitSentences(paragraphs[index].textContent, chunkLimit);
    state = 'speaking';
    updateToggle();
    markActive(paragraphs[index]);
    scrollToActive();
    speakChunk();
  }

  function pause() {
    if (state !== 'speaking') return;
    state = 'paused';
    try { synth.pause(); } catch {}
    updateToggle();
  }

  function resumePlay() {
    if (state !== 'paused') return;
    state = 'speaking';
    updateToggle();
    // Где пауза поддерживается — продолжаем с места; где фрагмент уже
    // завершился (Android) — повторяем текущее предложение.
    if (synth.paused) synth.resume();
    else if (!utterance) speakChunk();
  }

  // Конец книги: гасим подсветку, плеер возвращается в исходное состояние.
  function finish() {
    state = 'idle';
    utterance = null;
    markActive(null);
    updateToggle();
  }

  function stop() {
    if (state === 'idle' && !utterance) return;
    state = 'idle';
    utterance = null;
    try { synth.cancel(); } catch {}
    markActive(null);
    updateToggle();
  }

  // Смена голоса или скорости на лету: перечитываем текущий фрагмент заново.
  function restartChunk() {
    if (state !== 'speaking') return;
    utterance = null;
    try { synth.cancel(); } catch {}
    speakChunk();
  }

  function refreshParagraphs() {
    paragraphs = collectParagraphs();
    updateToggle();
  }

  // --- события ---

  toggle.addEventListener('click', () => {
    if (state === 'speaking') pause();
    else if (state === 'paused') resumePlay();
    else start();
  });
  stopButton.addEventListener('click', stop);
  if (stopMenuButton) {
    stopMenuButton.addEventListener('click', () => {
      menu.open = false;
      stop();
    });
  }

  voiceSelect.addEventListener('change', () => {
    const chosen = voices.find(item => voiceValue(item) === voiceSelect.value);
    if (!chosen) return;
    voice = chosen;
    saveSetting(voiceKey, voiceSelect.value);
    restartChunk();
  });
  rateSelect.addEventListener('change', () => {
    rate = clampRate(Number(rateSelect.value) || 1);
    saveSetting(rateKey, rate);
    restartChunk();
  });

  synth.addEventListener('voiceschanged', () => {
    fillVoices();
    if (state === 'idle' && !voices.length) showMessage(words.noVoice);
  });

  // Ручная прокрутка: читатель ушёл с этого места, поэтому озвучка
  // останавливается, а следующее нажатие «Слушать» начнёт с нового места.
  scrollBox.addEventListener('scroll', () => {
    if (performance.now() < programmaticUntil) return;
    if (state === 'idle') return;
    stop();
  }, {passive: true});
  scrollBox.addEventListener('scrollend', () => { programmaticUntil = 0; });

  // Ручной переход на другую страницу (кнопки, клавиши, колесо, прыжок).
  document.addEventListener('reader:page', stop);
  window.addEventListener('pagehide', stop);

  // Закрытие меню настроек по клику вне и по Escape.
  document.addEventListener('pointerdown', event => {
    if (menu.open && !menu.contains(event.target)) menu.open = false;
  }, {capture: true, passive: true});
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && menu.open) menu.open = false;
  });

  // --- запуск ---

  syncRateSelect();
  fillVoices();
  if (body.classList.contains('reader-loading')) document.addEventListener('reader:ready', refreshParagraphs);
  else refreshParagraphs();
  updateToggle();
}
