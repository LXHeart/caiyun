import { expect, test } from '@playwright/test'
import { authenticateAsAdmin, mockBackend } from './helpers/mockApi'

test.use({ video: 'off' })
const id = 'a'.repeat(32)
const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg=='
const state = (status: string) => ({ session_id: id, status, message: status === 'scanned' ? '已扫码，请在手机端确认登录' : '等待移动云盘 APP 扫码', expires_at: new Date(Date.now()+300000).toISOString(), poll_after: 3, account_id: status === 'completed' ? 99 : 0 })

test('APP 扫码在手机确认后添加账号，取消后停止轮询', async ({ page }) => {
  await mockBackend(page); await authenticateAsAdmin(page)
  await page.route('**/api/v1/accounts/qr/capabilities', r => r.fulfill({ json: { code: 200, data: { enabled: true, provider: 'china_mobile_app' } } }))
  let createBody: Record<string, unknown> | undefined
  let polls = 0; let cancels = 0; let confirmed = false
  await page.route('**/api/v1/accounts/qr', async r => {
    createBody = r.request().postDataJSON()
    await r.fulfill({ json: { code: 200, data: { ...state('waiting'), image: `data:image/png;base64,${png}` } } })
  })
  await page.route('**/api/v1/accounts/qr/*/poll', r => { polls++; return r.fulfill({ json: { code: 200, data: state(confirmed ? 'completed' : 'scanned') } }) })
  await page.route('**/api/v1/accounts/qr/*/cancel', r => { cancels++; return r.fulfill({ json: { code: 200, data: state('cancelled') } }) })
  await page.goto('/accounts'); await page.getByRole('button', { name: '添加账号' }).click()
  const dialog = page.getByRole('dialog', { name: '添加账号' })
  await dialog.getByRole('tab', { name: 'APP扫码登录' }).click()
  await dialog.getByPlaceholder('请输入扫码账号的手机号').fill('13800138000')
  await dialog.getByRole('button', { name: '生成二维码', exact: true }).click()
  await expect(dialog.getByRole('img', { name: '移动云盘 APP 登录二维码' })).toBeVisible()
  expect(createBody).toEqual({ phone: '13800138000', force: false, remark: '' })
  await expect(dialog.getByRole('status')).toHaveText('已扫码，请在手机端确认登录')
  await page.screenshot({ path: 'test-results/qr-app-confirmation.png' })
  await expect(dialog).toBeVisible()
  confirmed = true
  await expect(dialog).toBeHidden({ timeout: 7000 })
  await page.getByRole('button', { name: '添加账号' }).click()
  await dialog.getByRole('tab', { name: 'APP扫码登录' }).click()
  await expect(dialog.getByPlaceholder('请输入扫码账号的手机号')).toHaveValue('')
  await dialog.getByPlaceholder('请输入扫码账号的手机号').fill('13800138000')
  await dialog.getByRole('button', { name: '生成二维码', exact: true }).click()
  await expect(dialog.getByRole('img', { name: '移动云盘 APP 登录二维码' })).toBeVisible()
  const count = polls
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  await expect.poll(() => cancels).toBe(1)
  // Observe beyond the next scheduled poll to detect a leaked timer.
  await page.waitForTimeout(3500)
  expect(polls).toBe(count)
})

test('扫码错误保留在对话框中，不伪报成功', async ({ page }) => {
  await mockBackend(page); await authenticateAsAdmin(page)
  await page.route('**/api/v1/accounts/qr/capabilities', r => r.fulfill({ json: { code: 200, data: { enabled: true } } }))
  await page.route('**/api/v1/accounts/qr', r => r.fulfill({ json: { code: 200, data: { ...state('waiting'), image: `data:image/png;base64,${png}` } } }))
  await page.route('**/api/v1/accounts/qr/*/poll', r => r.fulfill({ json: { code: 200, data: { ...state('failed'), message: '扫码账号与填写的手机号不一致，请使用对应账号重新扫码' } } }))
  await page.goto('/accounts'); await page.getByRole('button', { name: '添加账号' }).click()
  const dialog = page.getByRole('dialog', { name: '添加账号' })
  await dialog.getByRole('tab', { name: 'APP扫码登录' }).click()
  await dialog.getByPlaceholder('请输入扫码账号的手机号').fill('13800138000')
  await dialog.getByRole('button', { name: '生成二维码', exact: true }).click()
  await expect(dialog.getByRole('status')).toContainText('扫码账号与填写的手机号不一致')
  await expect(dialog.getByRole('img', { name: '移动云盘 APP 登录二维码' })).toBeHidden()
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: '重新生成二维码' })).toBeEnabled()
})
