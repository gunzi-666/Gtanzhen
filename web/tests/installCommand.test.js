import test from 'node:test'
import assert from 'node:assert/strict'
import { spawnSync } from 'node:child_process'
import { installCommand } from '../src/installCommand.js'

test('installation uses a short-lived ticket, HTTPS enrollment and stdin', () => {
  const cmd = installCommand({ github_repo: 'test/repo', agent_name: 'test-1' }, 'wss://panel.invalid/api/agent', '123.ABC456')
  assert.match(cmd, /https:\/\/panel\.invalid\/api\/agent\/enroll/)
  assert.match(cmd, /--secret-stdin --name 'test-1'/)
  assert.match(cmd, /--data-binary @-/)
  assert.equal(spawnSync('bash', ['-n'], { input: cmd }).status, 0)
  assert.doesNotMatch(cmd, / -secret /)
})

test('invalid installation fields are rejected before copying', () => {
  const address = 'wss://panel.invalid/api/agent'
  const ticket = '123.ABC456'
  assert.throws(() => installCommand({ agent_name: 'not a name' }, address, ticket))
  assert.throws(() => installCommand({ github_repo: 'a/b/c' }, address, ticket))
  assert.throws(() => installCommand({}, 'http://panel.invalid/api/agent', ticket))
  assert.throws(() => installCommand({}, address, ''))
  assert.throws(() => installCommand({}, address+'?x=1', ticket))
  assert.match(installCommand({}, 'ws://127.0.0.1:8008/api/agent', ticket), /http:\/\/127.0.0.1:8008\/api\/agent\/enroll/)
  // 明文公网地址同样生成命令，安全提示由面板和 Agent 的日志负责。
  assert.match(installCommand({}, 'ws://panel.invalid:8008/api/agent', ticket), /http:\/\/panel\.invalid:8008\/api\/agent\/enroll/)
})
