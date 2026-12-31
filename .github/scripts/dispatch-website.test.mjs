import assert from 'node:assert/strict'
import test from 'node:test'
import { dispatchWebsite } from './dispatch-website.mjs'

const noWait = async () => {}

test('dispatches only the website main workflow and passes the exact release tag', async () => {
  for (const tag of ['v3.0.1', 'v3.1.0-beta.2', 'v3.1.0-rc.1']) {
    const link = await dispatchWebsite(tag, 'test-only', async (url, options) => {
      assert.equal(url, 'https://api.github.com/repos/Hypostasis-Cat/hypomux-web/actions/workflows/sync-changelog.yml/dispatches')
      assert.equal(options.method, 'POST')
      assert.equal(options.redirect, 'manual')
      assert.equal(options.headers.Authorization, 'Bearer test-only')
      assert.deepEqual(JSON.parse(options.body), { ref: 'main', inputs: { tag } })
      return Response.json({ workflow_run_id: 123, html_url: 'https://example.invalid/' })
    })
    assert.equal(link, 'https://github.com/Hypostasis-Cat/hypomux-web/actions/runs/123')
  }
})

test('does not send invalid input or an empty credential', async () => {
  const unexpected = () => assert.fail('Unexpected dispatch')
  for (const tag of ['main', 'refs/tags/v3.0.1', 'v3.0.1-rc.0', 'v3.0.1\nextra']) {
    await assert.rejects(dispatchWebsite(tag, 'test-only', unexpected), /release tag/)
  }
  await assert.rejects(dispatchWebsite('v3.0.1', '', unexpected), /WEBSITE_ACTIONS_TOKEN/)
})

test('retries transient failures but stops after a successful response with no body', async () => {
  let attempts = 0
  const url = await dispatchWebsite('v3.0.1', 'test-only', async () => {
    if (++attempts === 1) throw new Error('timeout')
    if (attempts === 2) return new Response(null, { status: 502 })
    return new Response(null, { status: 204 })
  }, noWait)
  assert.equal(attempts, 3)
  assert.ok(url.endsWith('/actions/workflows/sync-changelog.yml'))
})

test('does not retry permission errors or redirects or echo the response body', async () => {
  for (const status of [302, 401, 403, 404, 422]) {
    let attempts = 0
    await assert.rejects(dispatchWebsite('v3.0.1', 'test-only', async () => {
      attempts++
      return new Response('private details', { status })
    }, noWait), { message: `Website dispatch failed (HTTP ${status})` })
    assert.equal(attempts, 1)
  }
})
