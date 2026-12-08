import { expect, test } from '@playwright/test'
import { authenticateAsAdmin, mockBackend } from './helpers/mockApi'

test.use({ video: 'off' })

for (const force of [false, true]) {
  test(`短信登录${force ? '明确强制替换' : '默认保护'}当前凭据`, async ({ page }) => {
    await mockBackend(page)
    await authenticateAsAdmin(page)
    await page.route('**/api/v1/accounts/sms/capabilities', route => route.fulfill({ json: { code: 200, data: { enabled: true, provider: 'china_mobile_direct', manual_captcha: true } } }))
    let sendPayload: Record<string, unknown> | undefined
    let loginPayload: Record<string, unknown> | undefined
    await page.route('**/api/v1/accounts/sms/send', async route => {
      sendPayload = route.request().postDataJSON()
      await route.fulfill({ json: { code: 200, data: { phone: '13900009999', task_id: 'sms-fixture', status: 'completed', retry_after: 60, expires_at: '2026-12-08T06:00:00Z' } } })
    })
    await page.route('**/api/v1/accounts/sms/verify', async route => {
      loginPayload = route.request().postDataJSON()
      await route.fulfill({ json: { code: 200, data: { id: 99, phone: '13900009999', is_active: true } } })
    })

    await page.goto('/accounts')
    await page.getByRole('button', { name: '添加账号' }).click()
    const dialog = page.getByRole('dialog', { name: '添加账号' })
    await dialog.getByRole('tab', { name: '短信登录' }).click()
    await dialog.getByPlaceholder('请输入11位手机号').fill('13900009999')
    const forceCheckbox = dialog.getByRole('checkbox', { name: '强制替换已有凭据（当前凭据将立即失效）' })
    await expect(forceCheckbox).not.toBeChecked()
    if (force) {
      await dialog.getByText('强制替换已有凭据（当前凭据将立即失效）', { exact: true }).click()
      await expect(forceCheckbox).toBeChecked()
    }
    await dialog.getByRole('button', { name: '发送验证码' }).click()
    await expect.poll(() => sendPayload?.force).toBe(force)
    await dialog.getByPlaceholder('请输入6位验证码').fill('123456')
    if (force) await page.screenshot({ path: 'test-results/sms-force-login.png' })
    await dialog.getByRole('button', { name: '确定' }).click()
    await expect.poll(() => loginPayload?.force).toBe(force)
    expect(loginPayload?.task_id).toBe('sms-fixture')
    await expect(dialog).toBeHidden()
  })
}


test('官方滑块需手动确认且关闭对话框清除会话', async ({ page }) => {
  await mockBackend(page)
  await authenticateAsAdmin(page)
  await page.route('**/api/v1/accounts/sms/capabilities', route => route.fulfill({ json: { code: 200, data: { enabled: true } } }))
  let calls = 0
  const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVQIHWP4z8DwHwAFgAI/ScLbtAAAAABJRU5ErkJggg=='
  await page.route('**/api/v1/accounts/sms/send', async route => {
    calls += 1
    if (calls === 2) expect(route.request().postDataJSON()).toMatchObject({ task_id: 'manual-fixture', offset: 100 })
    await route.fulfill({ json: { code: 200, data: { phone: '13900009999', task_id: 'manual-fixture', status: calls === 1 ? 'captcha' : 'completed', retry_after: 60, expires_at: '2026-12-08T06:00:00Z', captcha: calls === 1 ? { picture: png, puzzle: png, width: 200, height: 80, puzzle_width: 40 } : null } } })
  })
  await page.goto('/accounts')
  await page.getByRole('button', { name: '添加账号' }).click()
  const dialog = page.getByRole('dialog', { name: '添加账号' })
  await dialog.getByRole('tab', { name: '短信登录（官方直连）' }).click()
  await dialog.getByPlaceholder('请输入11位手机号').fill('13900009999')
  await dialog.getByRole('button', { name: '发送验证码' }).click()
  const confirm = dialog.getByRole('button', { name: '确认拼图并发送' })
  await expect(confirm).toBeDisabled()
  expect(calls).toBe(1)
  await dialog.getByRole('slider', { name: '移动拼图' }).fill('100')
  await expect(confirm).toBeEnabled()
  await page.screenshot({ path: 'test-results/sms-manual-captcha.png' })
  await confirm.click()
  await expect.poll(() => calls).toBe(2)
  await expect(dialog.getByRole('slider')).toBeHidden()
  await dialog.getByRole('button', { name: '取消', exact: true }).click()
  await page.getByRole('button', { name: '添加账号' }).click()
  await dialog.getByRole('tab', { name: '短信登录（官方直连）' }).click()
  await expect(dialog.getByPlaceholder('请输入6位验证码')).toHaveValue('')
  await expect(dialog.getByRole('button', { name: '发送验证码' })).toBeEnabled()
})
