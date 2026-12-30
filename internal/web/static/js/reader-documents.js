import {openEPUB} from './reader-epub.js';

const body = document.getElementById('reader-body');
const scrollBox = document.getElementById('reader-scroll');
const status = document.getElementById('document-status');
const prev = document.getElementById('page-prev');
const next = document.getElementById('page-next');
const jump = document.getElementById('page-jump');
const dialog = document.getElementById('page-dialog');
const input = document.getElementById('page-number');
const pageTotal = document.getElementById('page-total');
const scaleDown = document.getElementById('font-dec');
const scaleUp = document.getElementById('font-inc');
const menu = document.querySelector('.reader-mobile-download');
const bookPath = '/library/book/' + body.dataset.bookId;
const sourcePath = bookPath + '/reader/source';
const kind = body.dataset.kind;
const scaleKey = 'reader:scale:' + kind;
const legacyScaleKey = scaleKey + ':' + body.dataset.bookId;
const clamp = (value, min, max) => Math.min(max, Math.max(min, value));

let scale = 1;
try { scale = clamp(Number(localStorage.getItem(scaleKey) || localStorage.getItem(legacyScaleKey)) || 1, 0.5, 3); } catch {}
let current = 1;
let total = 0;
let percent = 0;
let currentPosition = '';
let busy = false;
let renderer;
let pendingPosition;
let saveTimer;
let saveChain = Promise.resolve();

function showStatus(message = '') {
    status.hidden = !message;
    status.textContent = message;
}

function updateControls() {
    prev.disabled = busy || !total || (renderer?.atStart ? renderer.atStart() : current <= 1);
    next.disabled = busy || !total || (renderer?.atEnd ? renderer.atEnd() : current >= total);
    jump.disabled = busy || total <= 1;
    scaleDown.disabled = busy || !total || scale <= 0.5;
    scaleUp.disabled = busy || !total || scale >= 3;
    document.getElementById('page-count').textContent = total ? `${current}/${total}` : '–';
    document.getElementById('progress-label').textContent = `${Math.round(percent)}%`;
    input.max = Math.max(1, total);
    pageTotal.textContent = '/ ' + total;
}

function saveProgress(leaving = false) {
    clearTimeout(saveTimer);
    if (!pendingPosition) return;
    const form = new FormData();
    form.set('position', pendingPosition);
    form.set('_csrf', body.dataset.csrf);
    pendingPosition = null;
    const url = bookPath + '/progress';
    if (leaving && navigator.sendBeacon?.(url, form)) return;
    saveChain = saveChain.then(() => fetch(url, {
        method: 'POST', credentials: 'same-origin', body: form, keepalive: leaving,
    })).catch(() => {});
}

function scheduleProgress(position) {
    pendingPosition = position;
    clearTimeout(saveTimer);
    saveTimer = setTimeout(saveProgress, 700);
}

function updatePosition(page, pages, fraction, position, save = true) {
    total = Math.max(1, pages);
    current = clamp(page, 1, total);
    percent = clamp(fraction * 100, 0, 100);
    if (position) currentPosition = position;
    updateControls();
    if (save && position) scheduleProgress(position);
}

window.readerGetPosition = () => {
    if (kind === 'epub' && renderer?.getPosition) return renderer.getPosition() || currentPosition;
    return currentPosition || (total ? `page:${current}` : '');
};
window.readerGotoPosition = position => {
    if (!position || busy || !renderer) return;
    if (kind === 'epub') {
        if (renderer.goToPosition) epubNavigation(() => renderer.goToPosition(position));
        return;
    }
    const page = /^page:(\d+)$/.exec(position);
    if (page) {
        displayPage(Number(page[1]));
        return;
    }
    const fraction = /^percent:([\d.]+)$/.exec(position);
    if (fraction && total) {
        displayPage(Math.max(1, Math.ceil((Number(fraction[1]) / 100) * total)));
    }
};

function applyReaderSettings(settings) {
    if (kind === 'epub') renderer?.setStyle?.(settings);
}
document.addEventListener('reader:settings', event => applyReaderSettings(event.detail || {}));

async function checkedFetch(url, options) {
    const response = await fetch(url, {credentials: 'same-origin', ...options});
    if (!response.ok) throw new Error('HTTP ' + response.status);
    return response;
}

// pageWidth вписывает страницу в окно чтения: при масштабе 1 она видна
// целиком (и по ширине, и по высоте), поэтому колесо сразу листает, а не
// прокручивает. При увеличении (scale > 1) появляется прокрутка.
// aspect — отношение ширины страницы к её высоте.
function pageWidth(aspect) {
    const width = Math.min(scrollBox.clientWidth, 1000);
    const fit = aspect > 0 ? Math.min(width, scrollBox.clientHeight * aspect) : width;
    return Math.max(1, Math.floor(fit * scale));
}

async function openPDF() {
    const root = '/static/vendor/pdfjs/';
    const version = '?v=' + body.dataset.version;
    const pdfjs = await import(root + 'pdf.min.mjs' + version);
    pdfjs.GlobalWorkerOptions.workerSrc = root + 'pdf.worker.min.mjs' + version;
    const pdf = await pdfjs.getDocument({
        url: sourcePath,
        cMapUrl: root + 'cmaps/', cMapPacked: true,
        standardFontDataUrl: root + 'standard_fonts/',
        wasmUrl: root + 'wasm/', iccUrl: root + 'iccs/',
        // disableStream отключает потоковое чтение: перед первой страницей
        // PDF.js скачивает весь файл кусками (для книги 100 МБ это минуты).
        // disableAutoFetch оставляем: он лишь отключает фоновую догрузку
        // всего файла, нужные страницы запрашиваются по мере чтения.
        disableAutoFetch: true,
        isEvalSupported: false, enableXfa: false,
    }).promise;
    let activePage;
    return {
        pages: pdf.numPages,
        async display(page) {
            const pdfPage = await pdf.getPage(page);
            const base = pdfPage.getViewport({scale: 1});
            const viewport = pdfPage.getViewport({scale: pageWidth(base.width / base.height) / base.width});
            const density = Math.min(window.devicePixelRatio || 1, 2,
                Math.sqrt(10000000 / (viewport.width * viewport.height)),
                8192 / Math.max(viewport.width, viewport.height));
            const canvas = document.createElement('canvas');
            canvas.width = Math.max(1, Math.floor(viewport.width * density));
            canvas.height = Math.max(1, Math.floor(viewport.height * density));
            canvas.style.width = viewport.width + 'px';
            canvas.style.height = viewport.height + 'px';
            await pdfPage.render({canvasContext: canvas.getContext('2d'), viewport,
                transform: [density, 0, 0, density, 0, 0]}).promise;
            body.replaceChildren(canvas);
            if (activePage && activePage !== pdfPage) activePage.cleanup();
            activePage = pdfPage;
            if (page < pdf.numPages && !navigator.connection?.saveData) {
                pdf.getPage(page + 1).catch(() => {});
            }
        },
    };
}

async function openDjVu() {
    const {pages} = await (await checkedFetch(bookPath + '/reader/pages')).json();
    if (!Number.isSafeInteger(pages) || pages < 1) throw new Error('Invalid page count');
    const cache = new Map();
    function load(page) {
        if (!cache.has(page)) {
            const request = checkedFetch(bookPath + '/reader/page/' + page)
                .then(response => response.blob()).then(blob => URL.createObjectURL(blob));
            cache.set(page, request);
            request.catch(() => { if (cache.get(page) === request) cache.delete(page); });
        }
        return cache.get(page);
    }
    return {
        pages,
        async display(page) {
            const image = new Image();
            image.alt = `${page} / ${pages}`;
            image.src = await load(page);
            await image.decode();
            image.style.width = pageWidth(image.naturalWidth / image.naturalHeight) + 'px';
            image.style.height = 'auto';
            body.replaceChildren(image);
            for (const [number, request] of cache) {
                if (Math.abs(number - page) <= 1) continue;
                cache.delete(number);
                request.then(URL.revokeObjectURL, () => {});
            }
            if (page < pages && !navigator.connection?.saveData) load(page + 1).catch(() => {});
        },
    };
}

async function displayPage(page, resetScroll = true) {
    if (!renderer || busy) return;
    page = clamp(Math.round(page), 1, total);
    const oldTop = scrollBox.scrollTop;
    const oldLeft = scrollBox.scrollLeft;
    const oldWidth = scrollBox.scrollWidth;
    busy = true;
    updateControls();
    if (!body.firstElementChild) showStatus(body.dataset.loading);
    else showStatus();
    try {
        await renderer.display(page);
        showStatus();
        const ratio = scrollBox.scrollWidth / Math.max(1, oldWidth);
        scrollBox.scrollTop = resetScroll ? 0 : oldTop * ratio;
        scrollBox.scrollLeft = resetScroll ? 0 : oldLeft * ratio;
        updatePosition(page, total, page / total, `page:${page}`, resetScroll);
    } catch (error) {
        console.warn('Reader page', error);
        showStatus(body.dataset.error);
    } finally {
        busy = false;
        updateControls();
    }
}

async function navigate(direction) {
    if (busy || !renderer) return;
    menu.open = false;
    if (kind !== 'epub') {
        const page = current + direction;
        if (page >= 1 && page <= total) return displayPage(page);
        return;
    }
    return epubNavigation(() => renderer.turn(direction));
}

async function epubNavigation(action) {
    if (busy || !renderer) return;
    busy = true;
    updateControls();
    try {
        await action();
        showStatus();
    } catch (error) {
        console.warn('EPUB navigation', error);
        showStatus(body.dataset.error);
    } finally {
        busy = false;
        updateControls();
    }
}

function changeScale(amount) {
    if (busy || !renderer) return;
    scale = clamp(scale + amount, 0.5, 3);
    try { localStorage.setItem(scaleKey, scale); } catch {}
    if (kind === 'epub') renderer.setScale(scale);
    else displayPage(current, false);
    updateControls();
}

function handleKey(event) {
    if (dialog.open || busy || event.ctrlKey || event.altKey || event.metaKey ||
        event.target.closest?.('input, textarea, select, button, summary, [contenteditable]')) return;
    if (['ArrowRight', 'PageDown'].includes(event.key)) navigate(1);
    else if (['ArrowLeft', 'PageUp'].includes(event.key)) navigate(-1);
    else return;
    event.preventDefault();
}

prev.onclick = () => navigate(-1);
next.onclick = () => navigate(1);
scaleDown.onclick = () => changeScale(-0.25);
scaleUp.onclick = () => changeScale(0.25);
jump.onclick = () => {
    input.value = current;
    dialog.showModal();
    input.select();
};
document.getElementById('page-cancel').onclick = () => dialog.close();
document.getElementById('page-jump-form').addEventListener('submit', () => {
    const page = clamp(input.valueAsNumber || 1, 1, total);
    if (kind === 'epub') epubNavigation(() => renderer.jump(page));
    else displayPage(page);
});
for (const event of ['pointerdown', 'focusin']) {
    document.addEventListener(event, e => { if (!menu.contains(e.target)) menu.open = false; }, true);
}
menu.addEventListener('click', e => { if (e.target.closest('a')) menu.open = false; });
menu.addEventListener('keydown', e => { if (e.key === 'Escape') menu.open = false; });
window.addEventListener('blur', () => { menu.open = false; });
document.addEventListener('keydown', handleKey);
scrollBox.addEventListener('scroll', () => { menu.open = false; }, {passive: true});
// На устройствах с касанием (чаще всего мобильный) страницы листает
// горизонтальный свайп: палец влево — вперёд, вправо — назад. Вертикальные
// движения и увеличение двумя пальцами не перехватываем.
if (kind !== 'epub') {
    let touchX = 0, touchY = 0, touchAt = 0, tracking = false;
    scrollBox.addEventListener('touchstart', event => {
        tracking = event.touches.length === 1;
        if (!tracking) return;
        touchX = event.touches[0].clientX;
        touchY = event.touches[0].clientY;
        touchAt = event.timeStamp;
    }, {passive: true});
    scrollBox.addEventListener('touchend', event => {
        if (!tracking) return;
        tracking = false;
        const touch = event.changedTouches[0];
        if (!touch || event.timeStamp - touchAt > 800) return;
        const dx = touch.clientX - touchX;
        const dy = touch.clientY - touchY;
        if (Math.abs(dx) < 50 || Math.abs(dx) < Math.abs(dy) * 1.5) return;
        navigate(dx < 0 ? 1 : -1);
    }, {passive: true});
    scrollBox.addEventListener('touchcancel', () => { tracking = false; }, {passive: true});
}

// Колесо мыши листает страницы, когда прокручивать в этом направлении уже
// некуда: увеличенную страницу сначала докручиваем до края, как в FB2.
// Для EPUB прокруткой и перелистыванием управляет foliate.
if (kind !== 'epub') {
    let lastWheel = -Infinity;
    scrollBox.addEventListener('wheel', event => {
        if (dialog.open || event.ctrlKey || !event.deltaY) return;
        const down = event.deltaY > 0;
        const room = down
            ? scrollBox.scrollHeight - scrollBox.clientHeight - scrollBox.scrollTop
            : scrollBox.scrollTop;
        if (room > 1) return;
        event.preventDefault();
        if (event.timeStamp - lastWheel < 250) return;
        lastWheel = event.timeStamp;
        navigate(down ? 1 : -1);
    }, {passive: false});
}
document.addEventListener('visibilitychange', () => { if (document.hidden) saveProgress(true); });
window.addEventListener('pagehide', () => saveProgress(true));

async function start() {
    updateControls();
    try {
        if (kind === 'epub') {
            renderer = await openEPUB({body, sourcePath, scale, handleKey, onPosition: updatePosition});
            window.readerEpubApi = renderer;
            const viewport = document.querySelector('.reader-viewport');
            const read = (key, fallback) => {
                try { return localStorage.getItem(key) || fallback; } catch { return fallback; }
            };
            applyReaderSettings({
                theme: viewport?.dataset.readerTheme || read('reader:theme', body.dataset.theme || 'dark'),
                fontFamily: read('reader:fontFamily', 'serif'),
                lineHeight: read('reader:lineHeight', 'normal'),
                width: read('reader:width', 'normal'),
            });
            showStatus();
            updateControls();
            document.dispatchEvent(new Event('reader:ready'));
            return;
        }
        renderer = await (kind === 'pdf' ? openPDF() : openDjVu());
        total = renderer.pages;
        const position = /^page:(\d+)$/.exec(body.dataset.position);
        await displayPage(position ? Number(position[1]) : 1, true);
        document.dispatchEvent(new Event('reader:ready'));
        let lastSize = scrollBox.clientWidth + 'x' + scrollBox.clientHeight;
        let timer;
        const observer = new ResizeObserver(() => {
            // Размер страницы зависит и от ширины, и от высоты окна чтения.
            const size = scrollBox.clientWidth + 'x' + scrollBox.clientHeight;
            if (lastSize === size) return;
            lastSize = size;
            clearTimeout(timer);
            timer = setTimeout(() => displayPage(current, false), 150);
        });
        observer.observe(scrollBox);
    } catch (error) {
        console.warn('Reader initialization', error);
        showStatus(body.dataset.error);
    }
}

start();
