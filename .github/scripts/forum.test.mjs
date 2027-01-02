import test from 'node:test';
import assert from 'node:assert/strict';
import { hash } from 'node:crypto';
import { announce } from './forum.mjs';
import * as forum from './forum-guides.mjs';

test('замена статуса сохраняет метки и исключает конфликтующие статусы', () => {
  assert.deepEqual(forum.statusTags(['zip', 'новый', 'в работе'], 'решено'), ['zip', 'решено']);
  assert.throws(() => forum.statusTags(['zip'], 'неизвестно'));
  assert.throws(() => forum.statusTags(['zip','fb2','nas','docker','epub'], 'новый'));
});

test('синхронизация меняет только исходный пост и отклоняет чужую правку', () => {
  const topic = { tid: 6, cid: 3, mainPid: 7, posts: [{ pid: 9 }], title: 'Навигатор', tags: [{value: 'форум'}] };
  const previous = hash('sha256', 'старый текст');
  const plan = forum.editGuide(topic, 'старый текст', previous, 'новый текст');
  assert.deepEqual(plan, { path: '/api/v3/posts/7', body: { content: 'новый текст', title: 'Навигатор', tags: ['форум'] } });
  assert.equal(forum.editGuide(topic, 'новый текст', previous, 'новый текст'), null);
  assert.throws(() => forum.editGuide(topic, 'правка автора', previous, 'новый текст'));
  assert.throws(() => forum.editGuide({...topic, cid: 1}, 'старый текст', previous, 'после'));
});

const release = {
  tagName: 'v1.1.3', isDraft: false, isPrerelease: false,
  body: '## Changelog\n* abc1234 chore(release): 1.1.3\n* abc2345 Исправлен Telegram\n\n────────────\n### Как обновиться\nстарые команды',
};

test('в новость попадают изменения и нужная инструкция, но не служебный текст', async () => {
  const { topic, review } = await announce(release, '1.1.3');
  assert.match(topic.content, /Исправлен Telegram/);
  assert.doesNotMatch(topic.content, /chore|старые команды|abc2345/);
  assert.match(topic.content, /releases\/tag\/v1\.1\.3/);
  assert.match(review, /topic\/26\b/);
  assert.doesNotMatch(review, /topic\/27\b/);
});

test('черновик, предварительная и несовпадающая версии не публикуются', async () => {
  for (const change of [{ isDraft: true }, { isPrerelease: true }, { tagName: 'v1.1.4' }]) {
    await assert.rejects(announce({ ...release, ...change }, '1.1.3'));
  }
});

test('повтор после публикации на второй странице не создаёт дубликат', async () => {
  const pages = [];
  const result = await announce(release, '1.1.3', async path => {
    pages.push(path);
    return { pagination: { pageCount: 2 }, topics: [
      { title: pages.length === 1 ? 'Easy OPDS 1.1.30' : 'Easy OPDS 1.1.3', tid: 30 },
    ] };
  });
  assert.deepEqual(pages, ['/api/category/1?page=1', '/api/category/1?page=2']);
  assert.equal(result.tid, 30);
});

test('новая версия публикуется в новостях, а неподтверждённая отправка не считается успешной', async () => {
  const send = response => announce(release, '1.1.3', async (path, topic) => {
    if (!topic) return { topics: [], pagination: { pageCount: 1 } };
    assert.equal(path, '/api/v3/topics');
    assert.equal(topic.cid, 1);
    assert.equal(topic.title, 'Easy OPDS 1.1.3');
    return { response };
  });
  assert.equal((await send({ tid: 30 })).tid, 30);
  await assert.rejects(send({}), /не подтвердил/);
});
