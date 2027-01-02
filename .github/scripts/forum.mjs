import { appendFileSync, readFileSync } from 'node:fs';

const forum = 'https://eopds.ru';
const releases = 'https://github.com/iAHTOH/eopds/releases';
const guides = [
  [/установ|docker|compose|sqlite|postgres/i, [4, 9, 10, 11, 12, 14]],
  [/прокси|nginx|https/i, [13]],
  [/скан|inpx|zip|каталог/i, [15, 20]],
  [/пользовател|рол[ьи]|приглаш/i, [16]],
  [/копи[яиюй]|восстанов|backup/i, [17]],
  [/журнал|логир/i, [19]],
  [/читал|чтени|заклад|полк|fb2|epub|pdf|djvu/i, [21, 22, 25]],
  [/озвуч|голос|silero/i, [23]],
  [/\bopds\b/i, [24]],
  [/telegram|телеграм/i, [26, 29]],
  [/whatsapp/i, [27, 29]],
  [/smtp|почт|письм/i, [28]],
];

export async function announce(release, version, request) {
  const { tagName, body, isDraft, isPrerelease } = release;
  if (isDraft !== false || isPrerelease !== false || !/^v\d+\.\d+\.\d+$/.test(tagName) || tagName !== `v${version}`) {
    throw new Error('Нужен опубликованный стабильный релиз, совпадающий с VERSION');
  }
  const changes = body.split('────')[0].split(/\r?\n/)
    .filter(line => /^[-*] /.test(line))
    .map(line => line.replace(/^[-*] (?:[a-f0-9]{7,40} )?/i, '').trim())
    .filter(line => line && !line.startsWith('chore(release):'));
  const ids = new Set([18]);
  for (const [pattern, topics] of guides) {
    if (changes.some(line => pattern.test(line))) topics.forEach(id => ids.add(id));
  }
  const review = [...ids].map(id => `[Инструкция №${id}](${forum}/topic/${id})`).join(' · ');
  const notes = changes.slice(0, 10).map(line =>
    '- ' + line.slice(0, 300).replace(/([\\`*_[\]<>])/g, '\\$1').replaceAll('@', '@\u200b'));
  const topic = {
    cid: 1, title: `Easy OPDS ${version}`, tags: ['проект', 'новости', 'обновление'],
    content: [
      `Выпущена стабильная версия **Easy OPDS ${version}**.`,
      notes.join('\n'),
      `[Полный список изменений и файлы версии](${releases}/tag/${tagName}) · [Последний релиз](${releases}/latest)`,
      `Перед обновлением [сделайте резервную копию](${forum}/topic/17). [Как обновиться](${forum}/topic/18) · [Сообщить об ошибке](${forum}/category/6)`,
    ].filter(Boolean).join('\n\n'),
  };
  if (!request) return { topic, review };
  for (let page = 1; ; page++) {
    const { topics, pagination } = await request(`/api/category/1?page=${page}`);
    const existing = topics.find(t => t.title === topic.title);
    if (existing) return { topic, review, tid: existing.tid };
    if (!Number.isInteger(pagination?.pageCount)) throw new Error('Не удалось проверить список новостей');
    if (page >= pagination.pageCount) break;
  }
  const result = await request('/api/v3/topics', topic);
  if (!result.response?.tid) throw new Error('Форум не подтвердил публикацию');
  return { topic, review, tid: result.response.tid };
}

async function request(path, topic) {
  const response = await fetch(forum + path, {
    redirect: 'error', signal: AbortSignal.timeout(15000),
    ...(topic && {
      method: 'POST',
      headers: { Authorization: `Bearer ${process.env.FORUM_TOKEN}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(topic),
    }),
  });
  if (!response.ok) throw new Error(`Форум: ${path}, HTTP ${response.status}`);
  return response.json();
}

if (import.meta.main && ['--check', '--review', '--audit', '--sync', '--status'].includes(process.argv[2])) {
  const { run } = await import('./forum-guides.mjs');
  await run(process.argv.slice(2));
} else if (import.meta.main) {
  const version = readFileSync('VERSION', 'utf8').trim();
  const release = JSON.parse(readFileSync(0, 'utf8'));
  const { topic, review } = await announce(release, version);
  const report = text => {
    if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, text + '\n');
    else console.log(text);
  };
  report(`## ${topic.title}\n\n${topic.content}\n\n**Проверить вручную:** ${review}\n`);
  if (process.argv.includes('--publish') && process.env.FORUM_TOKEN) {
    const { tid } = await announce(release, version, request);
    report(`Новость: ${forum}/topic/${tid}`);
  } else {
    report('Только предпросмотр. Для отправки нужны --publish и FORUM_TOKEN.');
  }
}
