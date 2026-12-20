(function () {
  const edit = document.getElementById('book-genre-edit');
  const dialog = document.getElementById('book-genre-dialog');
  if (!edit || typeof dialog?.showModal !== 'function') return;

  const form = dialog.querySelector('form');
  const select = form.elements.genre;
  const submit = form.querySelector('button[type="submit"]');
  const error = document.getElementById('book-genre-error');
  const labels = document.getElementById('book-genre-labels');
  const feedback = document.getElementById('book-genre-feedback');

  edit.addEventListener('click', event => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    feedback.hidden = true;
    error.hidden = true;
    dialog.showModal();
  });
  form.querySelector('[data-genre-cancel]').addEventListener('click', event => {
    event.preventDefault();
    if (!submit.disabled) dialog.close();
  });
  dialog.addEventListener('cancel', event => {
    if (submit.disabled) event.preventDefault();
  });
  dialog.addEventListener('close', () => {
    form.reset();
    edit.focus({preventScroll: true});
  });

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (submit.disabled) return;
    const body = new URLSearchParams(new FormData(form));
    submit.disabled = true;
    select.disabled = true;
    error.hidden = true;
    try {
      const target = new URL(form.action);
      target.searchParams.set('lang', document.documentElement.lang);
      const response = await fetch(target, {
        method: 'POST', headers: {Accept: 'application/json'}, body,
      });
      if (!response.ok) throw new Error('Save failed');
      const genres = await response.json();
      const selected = new Set(genres.map(genre => genre.id));
      const links = document.createDocumentFragment();
      for (const [index, genre] of genres.entries()) {
        if (index) links.append(', ');
        const link = document.createElement('a');
        link.href = '/library/books?genre=' + encodeURIComponent(genre.id);
        link.textContent = genre.name;
        links.append(link);
      }
      labels.replaceChildren(links);
      for (const option of select.options) option.defaultSelected = selected.has(option.value);
      dialog.close();
      feedback.hidden = false;
      feedback.textContent = feedback.dataset.saved;
    } catch {
      error.hidden = false;
    } finally {
      submit.disabled = false;
      select.disabled = false;
    }
  });
})();
