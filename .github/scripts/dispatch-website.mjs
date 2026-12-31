import { appendFile } from 'node:fs/promises'
import { setTimeout as delay } from 'node:timers/promises'
import { pathToFileURL } from 'node:url'

const website = 'Hypostasis-Cat/hypomux-web'
const endpoint = `https://api.github.com/repos/${website}/actions/workflows/sync-changelog.yml/dispatches`

export async function dispatchWebsite(tag, token, request = fetch, wait = delay) {
  if (!/^v(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}(?:-(?:beta|rc)\.[1-9]\d*)?$/.test(tag)) {
    throw new Error('Expected a stable, Beta or RC release tag')
  }
  if (!token) throw new Error('WEBSITE_ACTIONS_TOKEN is missing from release-signing')

  // The website serializes refreshes and only commits a changed changelog.
  // Keep the token on the fixed GitHub API origin, even on redirects.
  let status
  for (const pause of [0, 3000, 12000]) {
    if (pause) await wait(pause)
    const response = await request(endpoint, {
      method: 'POST',
      redirect: 'manual',
      signal: AbortSignal.timeout(15000),
      headers: {
        Authorization: `Bearer ${token}`,
        Accept: 'application/vnd.github+json',
        'X-GitHub-Api-Version': '2026-03-10',
        'Content-Type': 'application/json',
      },
      body: JSON.stringify({ ref: 'main', inputs: { tag } }),
    }).catch(() => null)
    status = response?.status
    if (response?.ok) {
      const run = await response.json().catch(() => null)
      const id = run?.workflow_run_id
      return `https://github.com/${website}/actions/` + (Number.isSafeInteger(id) && id > 0
        ? `runs/${id}` : 'workflows/sync-changelog.yml')
    }
    if (status && status < 500 && status !== 429) break
  }
  throw new Error('Website dispatch failed' + (status ? ` (HTTP ${status})` : ' (network error)'))
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const tag = process.env.RELEASE_TAG
    const url = await dispatchWebsite(tag, process.env.WEBSITE_ACTIONS_TOKEN)
    console.log(`Requested website sync for ${tag}: ${url}`)
    if (process.env.GITHUB_STEP_SUMMARY) {
      await appendFile(process.env.GITHUB_STEP_SUMMARY, `[Website sync for ${tag}](${url})\n`)
    }
  } catch (error) {
    console.error(`::warning title=Website sync::${error.message}. Check the website sync workflow and the release-signing secret.`)
    process.exitCode = 1
  }
}
