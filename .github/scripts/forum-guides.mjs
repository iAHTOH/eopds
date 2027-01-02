import { hash } from 'node:crypto';
import { readFileSync, writeFileSync } from 'node:fs';

const origin = 'https://eopds.ru';
const read = file => readFileSync(file, 'utf8');
const save = (file, value) => writeFileSync(file, JSON.stringify(value, null, 2) + '\n');
const digest = text => hash('sha256', text);
const statuses = ['новый', 'уточнение', 'подтверждено', 'в работе', 'решено', 'исправлено'];

export function statusTags(tags, status) {
  if (!statuses.includes(status)) throw Error('Статус: ' + statuses.join(', '));
  const result = [...tags.filter(tag => !statuses.includes(tag)), status];
  if (result.length > 5) throw Error('Сначала сократите число тематических меток до четырёх');
  return result;
}

export function editGuide(topic, current, publishedHash, content) {
  if (topic.cid !== 3 || !Number.isSafeInteger(topic.mainPid) || topic.mainPid < 1 ||
      !content.trim() || content.length > 32767) throw Error('Проверьте раздел, первый пост и длину инструкции');
  if (current.trimEnd() === content.trimEnd()) return null;
  if (digest(current) !== publishedHash) throw Error(`Тема ${topic.tid} изменена на форуме. Сначала объедините правки.`);
  // При правке первого поста NodeBB нужен и заголовок, иначе обновляется
  // только исходный текст, а гостям продолжает отдаваться старая разметка.
  return { path: `/api/v3/posts/${topic.mainPid}`,
    body: { content, title: topic.title, tags: topic.tags.map(tag => tag.value) } };
}

async function api(path, body) {
  const token = process.env.FORUM_EDITOR_TOKEN;
  if (body && !token) throw Error('Нужен FORUM_EDITOR_TOKEN');
  const res = await fetch(origin + path, {
    redirect: 'error', signal: AbortSignal.timeout(15000),
    ...(body && { method: 'PUT', body: JSON.stringify(body),
      headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' } }),
  });
  if (!res.ok) throw Error(`${path}: HTTP ${res.status}`);
  const data = await res.json();
  if (body && data.status?.code !== 'ok') throw Error(`Не подтверждена запись ${path}`);
  return data;
}

async function getTopic(id) {
  if (!/^[1-9]\d*$/.test(id)) throw Error('Укажите номер темы');
  const topic = await api(`/api/topic/${id}`);
  if (String(topic.tid) !== id || topic.deleted) throw Error(`Неверная тема ${id}`);
  return topic;
}

async function raw(pid) {
  const post = await api(`/api/post/${pid}/raw`);
  if (post.pid !== pid || !post.content) throw Error(`Нет текста сообщения ${pid}`);
  return post.content;
}

// Ссылки на главы в самих инструкциях задают соответствие docs → темы.
function sources(guides) {
  const chapters = {};
  const links = new Set();
  for (const [id, text] of Object.entries(guides)) {
    let linked = false;
    for (const [, href] of text.matchAll(/\]\(([^)\s]+)\)/g)) {
      const url = new URL(href, origin);
      if (url.origin === origin) {
        links.add(url.pathname);
      } else if (url.href.startsWith('https://github.com/iAHTOH/eopds/blob/master/docs/')) {
        const path = url.pathname.slice('/iAHTOH/eopds/blob/master/'.length);
        linked = true;
        chapters[path] ??= { hash: digest(read(path)), topics: [] };
        if (!chapters[path].topics.includes(id)) chapters[path].topics.push(id);
      } else if (!['https://github.com/iAHTOH/eopds/releases/latest', 'https://demo.eopds.ru/', 'https://t.me/BotFather'].includes(url.href)) {
        throw Error(`Проверьте ссылку в теме ${id}: ${href}`);
      }
    }
    if (!linked) throw Error(`Тема ${id}: нет ссылок на docs`);
  }
  return { chapters, links };
}

async function checkLink(path) {
  let url = new URL(path, origin);
  for (let i = 0; i < 5 && url.origin === origin; i++) {
    const res = await fetch(url, { method: 'HEAD', signal: AbortSignal.timeout(15000), redirect: 'manual' });
    if (res.ok) return;
    const location = res.headers.get('location');
    if (!location || res.status < 300 || res.status >= 400) throw Error(`HTTP ${res.status}: ${path}`);
    url = new URL(location, url);
  }
  throw Error(`Проверьте перенаправление ${path}`);
}

export async function run(args) {
  const apply = args.at(-1) === '--publish';
  const [mode, id, status, ...extra] = apply ? args.slice(0, -1) : args;
  if (extra.length || (mode !== '--status' && status) || (!['--sync', '--status'].includes(mode) && (id || apply))) {
    throw Error('Лишние аргументы');
  }
  if (mode === '--status') {
    const topic = await getTopic(id);
    if (![5, 6].includes(topic.cid)) throw Error('Статусы только для поддержки и ошибок');
    const current = topic.tags.map(tag => tag.value);
    const tags = statusTags(current, status);
    console.log(`Тема ${id}: ${current.join(', ')} → ${tags.join(', ')}`);
    if (apply && JSON.stringify(tags) !== JSON.stringify(current)) await api(`/api/v3/topics/${id}/tags`, { tags });
    return;
  }
  const published = JSON.parse(read('forum/published.json'));
  const version = read('VERSION').trim();
  if (!/^\d+\.\d+\.\d+$/.test(version)) throw Error('Неверная VERSION');
  const guides = {};
  for (const key of Object.keys(published)) {
    guides[key] = read(`forum/guides/${key}.md`).replaceAll('{{VERSION}}', version).trimEnd();
  }
  const { chapters, links } = sources(guides);
  if (mode === '--review') return save('forum/chapters.json', chapters);
  const reviewed = JSON.parse(read('forum/chapters.json'));
  const stale = [...new Set([...Object.keys(chapters), ...Object.keys(reviewed)])]
    .filter(path => JSON.stringify(chapters[path]) !== JSON.stringify(reviewed[path]));
  if (stale.length) throw Error('Сверьте главы: ' + stale.map(path =>
    `${path} → темы ${(chapters[path] ?? reviewed[path]).topics.join(', ')}`).join('; '));
  if (mode === '--check') return;
  if (mode === '--audit') {
    for (const path of links) await checkLink(path);
    console.log(`Проверено ссылок форума: ${links.size}`);
  } else if (mode !== '--sync' || !Object.hasOwn(guides, id)) {
    throw Error('Для синхронизации: --sync НОМЕР [--publish]');
  }
  for (const key of mode === '--audit' ? Object.keys(guides) : [id]) {
    const topic = await getTopic(key);
    const current = await raw(topic.mainPid);
    const desired = guides[key];
    const plan = editGuide(topic, current, published[key], desired);
    if (plan) console.log(`Тема ${key}: подготовлено обновление`);
    if (mode === '--audit') continue;
    if (!apply) return console.log(desired);
    if (plan) {
      await api(plan.path, plan.body);
      if (digest(await raw(topic.mainPid)) !== digest(desired)) throw Error('Проверьте результат на форуме');
    }
    published[key] = digest(plan ? desired : current);
    save('forum/published.json', published);
  }
}
