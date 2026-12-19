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

    function setPreference(name, value) {
      const here = new URL(window.location.href);
      here.searchParams.set(name, value);
      window.location.assign(here.toString());
    }
    const theme = drawer.querySelector('[data-theme]');
    theme.addEventListener('click', event => {
      event.preventDefault();
      setPreference('theme', theme.dataset.theme);
    });
    document.getElementById('mobile-menu-language').addEventListener('change', event => {
      setPreference('lang', event.target.value);
    });
  }

  const form = search && search.querySelector('form');
  if (!form) return;
  const input = form.elements.q;
  const type = form.elements.by;
  const menu = form.querySelector('.search-type-menu');
  const results = form.querySelector('.suggest');
  let timer;
  let generation = 0;

  function hideSuggestions() {
    clearTimeout(timer);
    generation++;
    results.hidden = true;
  }

  function appendText(parent, className, value) {
    const item = document.createElement('div');
    item.className = className;
    item.textContent = value;
    parent.append(item);
  }

  function showSuggestions(items) {
    results.replaceChildren();
    if (!items.length) appendText(results, 'suggest-empty', form.dataset.empty);
    for (const book of items) {
      const link = document.createElement('a');
      link.className = 'suggest-item';
      link.href = '/library/book/' + encodeURIComponent(book.id);
      const image = document.createElement('img');
      image.className = 'suggest-cover';
      image.src = link.href + '/cover';
      image.alt = '';
      image.loading = 'lazy';
      image.addEventListener('error', () => { image.src = '/static/img/eopds_nocover.webp'; }, {once: true});
      const body = document.createElement('div');
      body.className = 'suggest-body';
      appendText(body, 'suggest-title', book.title);
      if (book.authors?.length) appendText(body, 'suggest-authors', book.authors.join(', '));
      if (book.annotation) appendText(body, 'suggest-annot', book.annotation);
      link.append(image, body);
      results.append(link);
    }
    results.hidden = false;
  }

  function suggest(delay) {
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
        if (current === generation) showSuggestions(data.items || []);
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
