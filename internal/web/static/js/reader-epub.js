const maxEntrySize = 64 * 1024 * 1024;
const publicationCSP = "default-src 'none'; script-src 'none'; style-src 'unsafe-inline' blob: data:; " +
    "img-src blob: data:; font-src blob: data:; media-src blob: data:; frame-src 'none'; form-action 'none'; base-uri 'none'";

async function zipLoader(sourcePath) {
    const zip = await import('../vendor/zipjs/zip.mjs');
    zip.configure({useWebWorkers: false});
    const head = await fetch(sourcePath, {method: 'HEAD', credentials: 'same-origin'});
    if (!head.ok) throw new Error('HTTP ' + head.status);
    let source;
    if (head.headers.get('Accept-Ranges') === 'bytes') {
        source = new zip.HttpRangeReader(location.origin + sourcePath, {preventHeadRequest: false});
    } else {
        const response = await fetch(sourcePath, {credentials: 'same-origin'});
        if (!response.ok) throw new Error('HTTP ' + response.status);
        source = new zip.BlobReader(await response.blob());
    }
    const reader = new zip.ZipReader(source);
    const entries = new Map((await reader.getEntries()).map(entry => [entry.filename, entry]));
    function load(name, writer) {
        const entry = entries.get(name);
        if (!entry || entry.directory) return null;
        if (entry.uncompressedSize > maxEntrySize) throw new Error('EPUB resource too large');
        return entry.getData(writer);
    }
    return {
        loadText: name => load(name, new zip.TextWriter()),
        loadBlob: name => load(name, new zip.BlobWriter()),
        getSize: name => entries.get(name)?.uncompressedSize || 0,
    };
}

// Book documents are sandboxed by Foliate, with scripts disabled by EOPDS.
// Apply a restrictive policy to their markup before creating the blob URL.
function safeMarkup(text, type) {
    const doc = new DOMParser().parseFromString(text, type);
    for (const element of doc.querySelectorAll('script, iframe, frame, object, embed, form, base, meta[http-equiv]')) {
        element.remove();
    }
    for (const element of doc.querySelectorAll('*')) {
        for (const attr of Array.from(element.attributes)) {
            if (/^on/i.test(attr.name)) element.removeAttributeNode(attr);
        }
    }
    const head = doc.querySelector('head');
    if (type !== 'image/svg+xml' && head) {
        const policy = doc.createElementNS(head.namespaceURI, 'meta');
        policy.setAttribute('http-equiv', 'Content-Security-Policy');
        policy.setAttribute('content', publicationCSP);
        head.prepend(policy);
    }
    return new XMLSerializer().serializeToString(doc);
}

export async function openEPUB({body, sourcePath, scale, handleKey, onPosition}) {
    const {EPUB} = await import('../vendor/foliate/epub.js');
    await import('../vendor/foliate/view.js');
    const book = await new EPUB(await zipLoader(sourcePath)).init();
    book.transformTarget.addEventListener('load', event => {
        if (event.detail.isScript) event.detail.allow = false;
    });
    book.transformTarget.addEventListener('data', event => {
        const {type, data} = event.detail;
        if (['text/html', 'application/xhtml+xml', 'image/svg+xml'].includes(type)) {
            event.detail.data = Promise.resolve(data).then(async content =>
                safeMarkup(content instanceof Blob ? await content.text() : content, type));
        }
    });
    const view = document.createElement('foliate-view');
    body.replaceChildren(view);
    await view.open(book);
    view.addEventListener('external-link', event => {
        event.preventDefault();
        try {
            const url = new URL(event.detail.href_);
            if (['http:', 'https:'].includes(url.protocol)) window.open(url.href, '_blank', 'noopener,noreferrer');
        } catch {}
    });
    view.addEventListener('load', event => event.detail.doc.addEventListener('keydown', handleKey));

    const palettes = {
        dark: {bg: '#161a20', fg: '#cbb99d', link: '#a8ceff', scheme: 'dark'},
        light: {bg: '#fbfaf7', fg: '#202731', link: '#205c95', scheme: 'light'},
        sepia: {bg: '#f4ecd8', fg: '#3b2f21', link: '#8a4b1f', scheme: 'light'},
    };
    const families = {
        serif: 'Georgia, "Liberation Serif", "Times New Roman", serif',
        sans: '"Helvetica Neue", Helvetica, Roboto, Arial, sans-serif',
        mono: 'ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
    };
    const lineHeights = {compact: 1.4, normal: 1.6, wide: 1.85};
    const viewport = body.closest('.reader-viewport');
    let currentScale = scale;
    let currentSettings = {};
    function currentTheme() {
        const saved = currentSettings.theme || viewport?.dataset.readerTheme || body.dataset.theme;
        return Object.hasOwn(palettes, saved) ? saved : 'light';
    }
    function applyStyles() {
        if (view.isFixedLayout) {
            view.renderer.setAttribute('zoom', currentScale);
            return;
        }
        const theme = currentTheme();
        const {bg, fg, link, scheme} = palettes[theme];
        const family = families[currentSettings.fontFamily] || families.serif;
        const lineHeight = lineHeights[currentSettings.lineHeight] || lineHeights.normal;
        view.renderer.setStyles(`html { color-scheme: ${scheme}; font-size: ${18 * currentScale}px !important; }
            html, body { background: ${bg} !important; color: ${fg} !important; }
            body { font-size: 1rem !important; line-height: ${lineHeight}; font-family: ${family}; }
            p, li, blockquote, dd { font-size: 1rem !important; line-height: ${lineHeight}; }
            a { color: ${link}; }
            img, svg { max-width: 100%; max-height: 100%; object-fit: contain; }`);
    }
    function setScale(value) {
        currentScale = value;
        applyStyles();
    }
    function setStyle(settings) {
        currentSettings = {...currentSettings, ...(settings || {})};
        applyStyles();
    }
    view.renderer.setAttribute('margin', '12px');
    view.renderer.setAttribute('max-column-count', '1');
    setScale(scale);
    let initialized = false;
    let total = 1;
    let currentPosition = '';
    view.addEventListener('relocate', event => {
        const {location, section, fraction, cfi} = event.detail;
        total = view.isFixedLayout ? section?.total : location?.total;
        total = Math.max(1, total || book.sections.length);
        const index = (view.isFixedLayout ? section?.current : location?.current) || 0;
        const progress = Number.isFinite(fraction) ? Math.min(1, Math.max(0, fraction)) : (index + 1) / total;
        const page = view.isFixedLayout ? index + 1 : Math.max(1, Math.ceil(progress * total));
        const position = cfi && new TextEncoder().encode(cfi).length <= 4096
            ? cfi : `percent:${(progress * 100).toFixed(2)}`;
        currentPosition = position;
        onPosition(page, total, progress, position, initialized);
    });
    const saved = body.dataset.position;
    const fraction = /^percent:(\d+(?:\.\d+)?)$/.exec(saved);
    const lastLocation = saved.startsWith('epubcfi(') ? saved :
        fraction ? {fraction: Math.min(1, Number(fraction[1]) / 100)} : null;
    await view.init({lastLocation});
    initialized = true;
    function flattenToc(items, level = 1, out = []) {
        for (const item of items || []) {
            if (item.label || item.href) {
                out.push({title: item.label || '', href: item.href || '', level});
            }
            if (Array.isArray(item.subitems) && item.subitems.length) {
                flattenToc(item.subitems, Math.min(level + 1, 4), out);
            }
        }
        return out;
    }
    function jumpTo(page) {
        return view.isFixedLayout ? view.goTo(page - 1) : view.goToFraction((page - 1) / total);
    }
    return {
        turn: direction => direction > 0 ? view.next() : view.prev(),
        jump: jumpTo,
        atStart: () => view.isFixedLayout ? view.lastLocation?.section?.current === 0 : view.renderer.atStart,
        atEnd: () => view.isFixedLayout ? view.lastLocation?.section?.current >= total - 1 : view.renderer.atEnd,
        setScale,
        setStyle,
        toc: () => flattenToc(book.toc || []),
        goToHref: href => view.goTo(href),
        getPosition: () => currentPosition,
        goToPosition(position) {
            if (!position) return;
            const page = /^page:(\d+)$/.exec(position);
            if (page) return jumpTo(Math.max(1, Math.min(total, Number(page[1]))));
            const percent = /^percent:([\d.]+)$/.exec(position);
            if (percent) return view.goToFraction(Math.min(1, Math.max(0, Number(percent[1]) / 100)));
            return view.goTo(position);
        },
    };
}
