import { appendFile, readFile } from 'node:fs/promises'
import { pathToFileURL } from 'node:url'
import { setTimeout as delay } from 'node:timers/promises'

const repository = 'Hypostasis-Cat/HypoMux'
const project = 'https://github.com/' + repository
const guild = '1584980128574734458'
const channel = '1584993576775979129'
const tagPattern = /^v(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}(?:-(beta|rc)\.[1-9]\d*)?$/

function check(condition, message) {
  if (!condition) throw new Error(message)
}

// Release notes start with a heading, sometimes a quoted warning, then a summary.
// Preserve the editor's wording, without active Markdown, mentions or arbitrary links.
export function summary(markdown) {
  const paragraphs = markdown.replaceAll('\r', '').replace(/^\s*>.*$/gm, '').split(/\n\s*\n/)
  const first = paragraphs.map(s => s.trim()).find(s => s && !/^(?:#|---|~~~|\x60{3}|<!--)/.test(s))
  const plain = (first || '')
    .replace(/!?\[([^\]]*)\]\([^)]+\)/g, '$1')
    .replace(/https?:\/\/\S+/gi, '')
    .replace(/<[^>]*>/g, '')
    .replace(/[\x60*_~|\\[\]]/g, '')
    .replaceAll('@', '＠')
    .replace(/\s+/g, ' ').trim()
  const points = [...plain]
  return points.length <= 440 ? plain : points.slice(0, 439).join('').trimEnd() + '…'
}

export function card(tag, zh, en, release) {
  const match = tagPattern.exec(tag)
  check(match && release.tag_name === tag, 'Invalid or mismatched release tag')
  const preview = Boolean(match[1])
  const label = match[1] === 'rc' ? 'RC' : 'Beta'
  check(release.draft === false && release.published_at && release.prerelease === preview,
    'Release not published or channel mismatch')
  const installer = 'HypoMux_Setup_' + tag.slice(1) + '.exe'
  check(release.assets.some(asset => asset.name === installer
    && asset.state === 'uploaded' && asset.size > 0), 'Published installer missing')
  const url = project + '/releases/tag/' + tag
  const english = summary(en)
  const chinese = summary(zh)
  check(chinese, 'No summary found in Chinese release notes')
  const links = ['[中文日志](' + url + ')']
  if (english) links.push('[English notes](' + project + '/blob/' + tag + '/.github/release-notes/' + tag + '.en.md)')
  const file = '/releases/download/' + tag + '/' + installer
  const downloads = ['[GitHub ↗](' + project + file + ')', '[CNB ↗](https://cnb.cool/' + repository + '/-' + file + ')']
  return {
    username: 'HypoMux Releases',
    avatar_url: 'https://hypomux.com/brand/HypoMux.png',
    allowed_mentions: { parse: [] },
    embeds: [{
      title: 'HypoMux ' + tag + (preview ? ' · ' + label + ' Preview / 预览版' : ' · Stable / 正式版'),
      url,
      color: preview ? 0xf59e0b : 0x16a34a,
      ...(preview && { description: '仅供预览测试，升级前请备份配置。\nPreview build. Back up your settings before upgrading.' }),
      fields: [
        { name: '更新摘要', value: chinese },
        { name: 'What’s new', value: english || 'The Windows build is available. See the release page for the full notes in Chinese.' },
        { name: '完整日志 · Release notes', value: links.join('  ·  ') },
        { name: '下载安装包 · Download (.exe)', value: downloads.join('  ·  ') },
      ],
      footer: { text: 'Windows 10/11 x64  ·  HypoMux Official' },
      timestamp: release.published_at,
    }],
  }
}

// Keep request URLs, tokens, response bodies and raw network errors out of CI logs.
// Only retry safe reads and the idempotent receipt, never an ambiguous Discord POST.
async function request(fetcher, url, options, label, attempts = 1) {
  for (let attempt = 1; ; attempt++) {
    let response
    try {
      response = await fetcher(url, { ...options, redirect: 'error', signal: AbortSignal.timeout(15000) })
      if (response.ok) return await response.json()
    } catch {
      // Native fetch errors can include the webhook token.
    }
    if (attempt >= attempts || (response && response.status < 500 && response.status !== 429)) {
      throw new Error(label + (response ? ' failed (HTTP ' + response.status + ')' : ' failed or timed out'))
    }
    await delay(1500 * attempt)
  }
}

export async function run(mode, env, fetcher = fetch, loadNotes = readFile) {
  const send = mode === '--send'
  check(send || mode === '--preview', 'Choose --preview or --send')
  check(env.GITHUB_REPOSITORY === repository && env.GITHUB_EVENT_NAME === 'workflow_dispatch',
    'Unsupported trigger or repository')
  const tag = send ? env.GITHUB_REF_NAME : env.PREVIEW_TAG
  check(tagPattern.test(tag) && env.GITHUB_REF === (send ? 'refs/tags/' + tag : 'refs/heads/main'),
    'Expected a version tag for publish or main for preview')
  check(/^[a-f0-9]{40}$/.test(env.GITHUB_SHA) && env.GH_TOKEN, 'Missing GitHub context')
  const hook = env.DISCORD_RELEASES_WEBHOOK || ''
  check(/^https:\/\/discord\.com\/api\/(?:v\d+\/)?webhooks\/\d+\/[\w-]+$/.test(hook),
    'Invalid DISCORD_RELEASES_WEBHOOK')
  const github = (path, body) => request(fetcher, 'https://api.github.com/repos/' + repository + path, {
    headers: { authorization: 'Bearer ' + env.GH_TOKEN, 'content-type': 'application/json' },
    ...(body && { method: 'POST', body: JSON.stringify(body) }),
  }, body ? 'Recording Discord receipt' : 'GitHub lookup', 3)

  const context = 'discord/releases/' + tag
  // Tag dispatches point to the tagged commit. The context separates tags at the same SHA.
  const ref = send ? env.GITHUB_SHA : tag
  for (let page = 1; ; page++) {
    const statuses = await github('/commits/' + ref + '/statuses?per_page=100&page=' + page)
    if (send && statuses.some(s => s.context === context && s.state === 'success')) {
      return 'Already announced ' + tag + '. Skipping.'
    }
    if (statuses.length < 100 || !send) break
  }
  const release = await github('/releases/tags/' + tag)
  const base = '.github/release-notes/' + tag
  const zh = await loadNotes(base + '.md', 'utf8')
  const en = await loadNotes(base + '.en.md', 'utf8').catch(error => {
    if (error.code === 'ENOENT') return ''
    throw error
  })
  const payload = card(tag, zh, en, release)
  const destination = await request(fetcher, hook, {}, 'Discord destination check', 3)
  check(destination.type === 1 && destination.guild_id === guild && destination.channel_id === channel,
    'Webhook does not point to HypoMux Official #releases')
  if (!send) {
    const embed = payload.embeds[0]
    return ['## Preview only · No message sent', 'Verified HypoMux Official #releases', '### ' + embed.title,
      embed.description, ...embed.fields.map(f => '**' + f.name + '**\n\n' + f.value)].filter(Boolean).join('\n\n')
  }
  const message = await request(fetcher, hook + '?wait=true', {
    method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(payload),
  }, 'Discord delivery. Check #releases before retrying')
  check(message.channel_id === channel && /^\d+$/.test(message.id), 'Check #releases before retrying')
  const receipt = 'https://discord.com/channels/' + guild + '/' + channel + '/' + message.id
  try {
    await github('/statuses/' + env.GITHUB_SHA, {
      context, state: 'success', description: 'Announced ' + tag + ' in #releases', target_url: receipt,
    })
  } catch {
    throw new Error('Message delivered but receipt not saved. Do not resend. Check ' + receipt)
  }
  return 'Announced [' + tag + '](' + receipt + ') in #releases.'
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const result = await run(process.argv[2], process.env)
    console.log(result)
    if (process.env.GITHUB_STEP_SUMMARY) await appendFile(process.env.GITHUB_STEP_SUMMARY, result + '\n')
  } catch (error) {
    console.error('::error::' + error.message)
    process.exitCode = 1
  }
}
