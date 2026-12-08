import { expect, test } from '@playwright/test'
import { authenticateAsAdmin, mockBackend } from './helpers/mockApi'

test.use({ video: 'off' })

test('刷新后恢复运行状态，查看日志跳到账号明细并自动显示完成结果', async ({ page }) => {
  await mockBackend(page); await authenticateAsAdmin(page)
  let completed = false
  let logAccount = ''
  const timestamp = new Date().toISOString()
  const result = { id: 88, account_id: 1, task_type: 'signin', status: 'success', message: '可见性回归签到完成', cloud_gained: 10, execution_time: 100, created_at: timestamp }
  await page.route('**/api/v1/operations', r => r.fulfill({ json: { code: 0, message: '', data: { operations: [{ operation_id: 'runtime-fixture', type: 'account.task.execute', account_id: 1, status: completed ? 'succeeded' : 'running', queued_at: timestamp, started_at: timestamp, created_at: timestamp, updated_at: completed ? new Date(Date.parse(timestamp) + 10000).toISOString() : timestamp, attempt_count: 1 }] } } }))
  await page.route('**/api/v1/tasks/logs?**', r => {
    logAccount = new URL(r.request().url()).searchParams.get('account_id') || ''
    return r.fulfill({ json: { code: 0, message: '', data: { task_logs: completed ? [result] : [], total: completed ? 1 : 0, page: 1, page_size: 20 } } })
  })
  await page.goto('/accounts'); await page.reload()
  await page.getByRole('button', { name: /1 个后台任务正在处理/ }).click()
  await page.getByRole('link', { name: /查看运行日志/ }).click()
  await expect(page).toHaveURL(/\/logs\?view=details&account_id=1/)
  await expect(page.getByRole('region', { name: '最近后台任务' })).toContainText('执行中')
  await expect(page.getByText('任务正在后台执行', { exact: false })).toBeVisible()
  completed = true
  await expect(page.getByText('可见性回归签到完成', { exact: false })).toBeVisible({ timeout: 10000 })
  await expect(page.getByRole('region', { name: '最近后台任务' })).toContainText('已完成', { timeout: 10000 })
  expect(logAccount).toBe('1')
  await expect(page.locator('.el-table__row .el-tag').filter({ hasText: '成功' })).toBeVisible()
  await expect(page.locator('.el-table__row').getByText('签到', { exact: true })).toBeVisible()
  await page.screenshot({ path: 'test-results/runtime-logs.png' })
})

test('空商品目录可在兑换中心手动同步并刷新，未触发兑换', async ({ page }) => {
  await mockBackend(page); await authenticateAsAdmin(page)
  let synced = false
  let syncs = 0
  let mutations = 0
  page.on('request', req => { if (req.method() === 'POST' && /exchange/.test(new URL(req.url()).pathname)) mutations++ })
  const product = { id: 101, prize_id: 'fixture-101', prize_name: '同步测试商品', p_order: 100, category: '月卡', daily_remainder_count: 8, daily_limit_count: 10, stock_status: 'available', is_active: true, is_deleted: false }
  await page.route('**/api/v1/products/search?**', r => r.fulfill({ json: { code: 0, message: '', data: { products: synced ? [product] : [], total: synced ? 1 : 0 } } }))
  await page.route('**/api/v1/products/update', r => {
    expect(r.request().postDataJSON().account_id).toBe(1)
    syncs++; synced = true
    return r.fulfill({ json: { code: 0, message: '', data: { account_id: 1, count: 1 } } })
  })
  await page.goto('/exchange')
  await expect(page.getByText('当前展示 0 个商品')).toBeVisible()
  expect(syncs).toBe(0)
  await page.getByRole('button', { name: '同步商品', exact: true }).click()
  await expect(page.getByText('已同步 1 个商品')).toBeVisible()
  await expect(page.getByText('当前展示 1 个商品')).toBeVisible()
  await expect(page.getByText('同步测试商品', { exact: true }).first()).toBeVisible()
  expect(syncs).toBe(1); expect(mutations).toBe(0)
  await page.screenshot({ path: 'test-results/runtime-products.png' })
})
