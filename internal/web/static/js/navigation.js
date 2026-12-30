(function () {
  const narrow = window.matchMedia('(max-width: 900px)');
  const drawer = document.getElementById('mobile-menu');
  const menuButton = document.getElementById('mobile-menu-toggle');
  const sections = document.getElementById('settings-sections');
  const search = document.getElementById('site-search');
  const searchSlot = document.getElementById('mobile-search-slot');
  const desktopSlot = search && search.parentNode;

  function layout() {
    if (searchSlot && search) {
      const target = narrow.matches ? searchSlot : desktopSlot;
      if (search.parentNode !== target) target.prepend(search);
    }
    if (sections) sections.open = !narrow.matches;
    if (!narrow.matches && drawer?.open) drawer.close();
  }
  layout();
  narrow.addEventListener('change', layout);

  if (drawer && menuButton) {
    menuButton.addEventListener('click', () => {
      drawer.showModal();
      menuButton.setAttribute('aria-expanded', 'true');
      document.documentElement.classList.add('mobile-menu-open');
    });
    drawer.addEventListener('close', () => {
      menuButton.setAttribute('aria-expanded', 'false');
      document.documentElement.classList.remove('mobile-menu-open');
      if (narrow.matches) menuButton.focus({preventScroll: true});
    });
    drawer.addEventListener('click', event => {
      if (event.target !== drawer) return;
      const rect = drawer.getBoundingClientRect();
      if (event.clientX > rect.right || event.clientX < rect.left ||
          event.clientY > rect.bottom || event.clientY < rect.top) drawer.close();
    });
  }


  // Сохранение позиции прокрутки списков при возврате «Назад» и обновлении.
  try {
    const scrollKey = 'eopds:scroll:' + location.pathname + location.search;
    let scrollTimer;
    const saveScroll = () => {
      clearTimeout(scrollTimer);
      scrollTimer = setTimeout(() => {
        try { sessionStorage.setItem(scrollKey, String(window.scrollY || 0)); } catch {}
      }, 120);
    };
    window.addEventListener('scroll', saveScroll, {passive: true});
    window.addEventListener('pagehide', () => {
      try { sessionStorage.setItem(scrollKey, String(window.scrollY || 0)); } catch {}
    });
    const navEntry = performance.getEntriesByType && performance.getEntriesByType('navigation')[0];
    const restore = (event) => {
      if (!event.persisted && navEntry && navEntry.type !== 'back_forward') return;
      let y = 0;
      try { y = Number(sessionStorage.getItem(scrollKey)) || 0; } catch {}
      if (y > 0) requestAnimationFrame(() => window.scrollTo(0, y));
    };
    window.addEventListener('pageshow', restore);
    document.querySelectorAll('.pager a').forEach((link) => {
      link.addEventListener('click', () => {
        try { sessionStorage.removeItem('eopds:scroll:' + link.href); } catch {}
      });
    });
  } catch {}

  // Сохраняем страницу, фильтры и якорь. У алфавита и локали общее имя lang.
  function preferenceURL(name, value) {
    const here = new URL(window.location.href);
    const lang = here.searchParams.get('lang');
    if (name === 'lang' && /^[01239]$/.test(lang)) here.searchParams.set('alphabet', lang);
    here.searchParams.set(name, value);
    return here;
  }
  document.querySelectorAll('.theme-toggle, #mobile-menu [data-theme]').forEach(link => {
    const theme = new URL(link.href).searchParams.get('theme');
    link.href = preferenceURL('theme', theme);
    link.addEventListener('click', () => { link.href = preferenceURL('theme', theme); });
  });
  document.querySelectorAll('.lang-picker select, #mobile-menu-language').forEach(select => {
    select.addEventListener('change', () => window.location.assign(preferenceURL('lang', select.value)));
  });

  const form = search && search.querySelector('form');
  if (!form) return;
  const input = form.elements.q;
  const type = form.elements.by;
  const menu = form.querySelector('.search-type-menu');
  const results = document.getElementById('site-suggestions');
  const empty = document.getElementById('site-suggest-empty');
  let timer;
  let generation = 0;
  let active = -1;

  function hideSuggestions() {
    clearTimeout(timer);
    generation++;
    results.children[active]?.setAttribute('aria-selected', 'false');
    active = -1;
    input.setAttribute('aria-expanded', 'false');
    input.removeAttribute('aria-activedescendant');
    results.hidden = true;
    empty.hidden = true;
    empty.textContent = '';
  }

  function appendText(parent, className, value, pattern) {
    const item = document.createElement('div');
    item.className = className;
    let offset = 0;
    for (const match of value.matchAll(pattern)) {
      item.append(value.slice(offset, match.index));
      const mark = document.createElement('mark');
      mark.textContent = match[0];
      item.append(mark);
      offset = match.index + match[0].length;
    }
    item.append(value.slice(offset));
    parent.append(item);
  }

  function selectSuggestion(index) {
    results.children[active]?.setAttribute('aria-selected', 'false');
    active = index;
    const option = results.children[index];
    option.setAttribute('aria-selected', 'true');
    input.setAttribute('aria-activedescendant', option.id);
    option.scrollIntoView({block: 'nearest', inline: 'nearest'});
  }

  function showSuggestions(items, query, direction) {
    results.replaceChildren();
    if (!items.length) {
      empty.hidden = false;
      empty.textContent = form.dataset.empty;
      return;
    }
    const pattern = new RegExp(query.replace(/[.*+?^$(){}|[\]\\]/g, '\\$&'), 'giu');
    for (const [index, item] of items.entries()) {
      const author = item.kind === 'author';
      const id = encodeURIComponent(item.id);
      const link = document.createElement('a');
      link.id = 'site-suggestion-' + index;
      link.className = 'suggest-item';
      link.href = author ? '/library/books?author=' + id : '/library/book/' + id;
      link.tabIndex = -1;
      link.setAttribute('role', 'option');
      link.setAttribute('aria-selected', 'false');
      if (!author) {
        const image = document.createElement('img');
        image.className = 'suggest-cover';
        image.src = link.href + '/cover';
        image.alt = '';
        image.loading = 'lazy';
        image.addEventListener('error', () => { image.src = '/static/img/eopds_nocover.webp'; }, {once: true});
        link.append(image);
      }
      const body = document.createElement('div');
      body.className = 'suggest-body';
      appendText(body, 'suggest-title', item.title, pattern);
      if (item.authors?.length) appendText(body, 'suggest-authors', item.authors.join(', '), pattern);
      if (item.series?.length) appendText(body, 'suggest-series', item.series.join(', '), pattern);
      if (item.annotation) appendText(body, 'suggest-annot', item.annotation, pattern);
      link.append(body);
      results.append(link);
    }
    results.hidden = false;
    input.setAttribute('aria-expanded', 'true');
    if (direction) selectSuggestion(direction > 0 ? 0 : items.length - 1);
  }

  function suggest(delay, direction) {
    hideSuggestions();
    const query = input.value.trim();
    if (Array.from(query).length < 2) return;
    const params = new URLSearchParams({q: query, by: type.value});
    const current = generation;
    timer = setTimeout(async () => {
      try {
        const response = await fetch('/library/suggest?' + params);
        if (!response.ok) return;
        const data = await response.json();
        if (current === generation) showSuggestions(data.items || [], query, direction);
      } catch {
        if (current === generation) results.hidden = true;
      }
    }, delay);
  }

  function changeType() {
    input.placeholder = type.selectedOptions[0].dataset.ph;
    suggest(0);
  }
  menu.addEventListener('click', event => {
    const choice = event.target.closest('[data-by]');
    if (!choice) return;
    type.value = choice.dataset.by;
    input.focus();
    changeType();
  });
  type.addEventListener('change', changeType);
  input.addEventListener('input', () => suggest(220));
  input.addEventListener('focus', () => suggest(0));
  input.addEventListener('keydown', event => {
    if (event.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === 'Escape' && (!results.hidden || !empty.hidden)) {
      event.preventDefault();
      hideSuggestions();
    } else if (event.key === 'Tab') {
      hideSuggestions();
    } else if (event.key === 'Enter' && active >= 0) {
      event.preventDefault();
      window.location.assign(results.children[active].href);
    } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (Array.from(input.value.trim()).length < 2) return;
      event.preventDefault();
      const direction = event.key === 'ArrowDown' ? 1 : -1;
      const size = results.children.length;
      if (results.hidden || !size) {
        suggest(0, direction);
        return;
      }
      const next = active < 0 ? (direction > 0 ? 0 : size - 1) : active + direction;
      selectSuggestion(Math.max(0, Math.min(size - 1, next)));
    }
  });
  document.addEventListener('click', event => {
    if (!form.contains(event.target)) hideSuggestions();
  });
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape') hideSuggestions();
  });
  form.addEventListener('submit', event => {
    if (!input.value.trim()) event.preventDefault();
    hideSuggestions();
  });
})();
