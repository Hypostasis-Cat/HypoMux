import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { card, run, summary } from './discord-release.mjs'

const tag = 'v3.0.0-beta.2'
const sha = 'a'.repeat(40)
const hook = 'https://discord.com/api/webhooks/123/test-only'
const env = {
  GITHUB_REPOSITORY: 'Hypostasis-Cat/HypoMux',
  GITHUB_EVENT_NAME: 'workflow_dispatch',
  GITHUB_REF: 'refs/tags/' + tag,
  GITHUB_REF_NAME: tag,
  GITHUB_SHA: sha,
  GH_TOKEN: 'test-only',
  DISCORD_RELEASES_WEBHOOK: hook,
}
const destination = { type: 1, guild_id: '1584980128574734458', channel_id: '1584993576775979129' }

function release(version = tag) {
  return {
    tag_name: version, draft: false, prerelease: version.includes('-'),
    published_at: '2026-12-22T12:00:00Z',
    assets: [{ name: 'HypoMux_Setup_' + version.slice(1) + '.exe', size: 10, state: 'uploaded' }],
  }
}

function fixture({ target = destination, rejectPost = false } = {}) {
  const requests = [], receipts = [], posts = []
  async function fetcher(url, options) {
    requests.push(url)
    assert.equal(options.redirect, 'error')
    if (url.startsWith('https://discord.com/')) {
      assert.equal(options.headers?.authorization, undefined)
      if (url === hook) return Response.json(target)
      assert.equal(url, hook + '?wait=true')
      assert.equal(options.method, 'POST')
      posts.push(JSON.parse(options.body))
      if (rejectPost) throw new Error('Unknown outcome at ' + url)
      return Response.json({ channel_id: destination.channel_id, id: '456' })
    }
    assert.ok(url.startsWith('https://api.github.com/repos/Hypostasis-Cat/HypoMux/'))
    assert.equal(options.headers.authorization, 'Bearer test-only')
    if (url.includes('/commits/') && url.includes('/statuses?')) return Response.json(receipts)
    if (url.endsWith('/releases/tags/' + tag)) return Response.json(release())
    assert.ok(url.endsWith('/statuses/' + sha))
    receipts.push(JSON.parse(options.body))
    return Response.json({})
  }
  return { fetcher, requests, receipts, posts }
}

test('Stable, Beta and RC notices use only the matching installer and release notes', () => {
  for (const version of ['v2.8.2', tag, 'v3.0.0-rc.1']) {
    const payload = card(version, '本次更新', 'Changes', release(version))
    assert.deepEqual(payload.allowed_mentions, { parse: [] })
    const embed = payload.embeds[0]
    const preview = version.includes('-')
    assert.equal(embed.color, preview ? 0xf59e0b : 0x16a34a)
    assert.ok(embed.title.includes(preview ? '预览版' : '正式版'))
    assert.equal(Boolean(embed.description?.includes('备份')), preview)
    assert.ok(embed.fields[2].value.includes('/blob/' + version + '/.github/release-notes/' + version + '.en.md'))
    const installer = '/releases/download/' + version + '/HypoMux_Setup_' + version.slice(1) + '.exe'
    assert.ok(embed.fields[3].value.includes('https://github.com/Hypostasis-Cat/HypoMux' + installer))
    assert.ok(embed.fields[3].value.includes('https://cnb.cool/Hypostasis-Cat/HypoMux/-' + installer))
  }
})

test('summaries skip quoted notices, flatten Markdown and neutralize mentions', () => {
  assert.equal(summary('## Title\r\n\r\n> Quoted\r\n>\r\n> Warning\r\n\r\n**Hello** [world](https://example.com)\n@everyone <@123>\n\n### Details'), 'Hello world ＠everyone')
  assert.ok(summary('🐈'.repeat(1200)).length < 1024)
  assert.doesNotMatch(card(tag, '测试', '', release()).embeds[0].fields[2].value, /\.en\.md/)
})

test('rejects unpublished, mistagged, mismatched and incomplete releases', () => {
  for (const patch of [{ draft: true }, { published_at: null }, { prerelease: false }, { tag_name: 'v2.8.2' }, { assets: [] }]) {
    assert.throws(() => card(tag, '测试', 'Test', { ...release(), ...patch }))
  }
  for (const version of ['v2', 'v1.2.3-dev', 'v1.2.3-beta.0', '../test']) {
    assert.throws(() => card(version, '测试', 'Test', release(version)))
  }
})

test('manual preview checks the live destination without writing to either service', async () => {
  const f = fixture()
  const output = await run('--preview', { ...env, GITHUB_REF: 'refs/heads/main', PREVIEW_TAG: tag }, f.fetcher)
  assert.ok(f.requests.includes(hook))
  assert.match(output, /No message sent/)
  assert.match(output, /首页/)
  assert.match(output, /Beta 2 lets you/)
  assert.equal(f.posts.length + f.receipts.length, 0)
})

test('successful delivery records a per-tag receipt and a rerun stays silent', async () => {
  const f = fixture()
  await run('--send', env, f.fetcher)
  assert.equal(f.posts.length, 1)
  assert.equal(f.receipts[0].context, 'discord/releases/' + tag)
  assert.ok(f.receipts[0].target_url.endsWith('/' + destination.channel_id + '/456'))
  assert.match(await run('--send', env, f.fetcher), /Already announced/)
  assert.equal(f.posts.length, 1)
})

test('wrong channel, invalid trigger, fork and unrelated webhook cannot post', async () => {
  const f = fixture({ target: { ...destination, channel_id: '42' } })
  for (const patch of [{}, { GITHUB_REF: 'refs/heads/main' }, { GITHUB_EVENT_NAME: 'pull_request' },
    { GITHUB_REPOSITORY: 'fork/HypoMux' }, { DISCORD_RELEASES_WEBHOOK: 'https://example.org/' }]) {
    await assert.rejects(run('--send', { ...env, ...patch }, f.fetcher))
  }
  assert.equal(f.posts.length + f.receipts.length, 0)
})

test('an ambiguous delivery is not automatically repeated or logged with a token', async () => {
  const f = fixture({ rejectPost: true })
  await assert.rejects(run('--send', env, f.fetcher), error =>
    error.message.includes('Check #releases') && !error.message.includes(hook))
  assert.equal(f.posts.length, 1)
  assert.equal(f.receipts.length, 0)
})

test('only a successful publish can request delivery, manual previews cannot', async () => {
  const build = await readFile('.github/workflows/build.yml', 'utf8')
  const notice = build.slice(build.indexOf('\n  discord:'))
  assert.match(notice, /needs: release/)
  assert.match(notice, /inputs.signing_mode == 'publish'/)
  assert.match(notice, /needs.release.result == 'success'/)
  assert.match(notice, /discord-release\.mjs --send/)
  const preview = await readFile('.github/workflows/discord-preview.yml', 'utf8')
  assert.doesNotMatch(preview, /--send|: write/)
})
