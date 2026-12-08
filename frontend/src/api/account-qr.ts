import request from './axios'
import type { ApiResponse } from './response'
import type { QRLoginCapabilities, QRLoginRequest, QRLoginStatus } from './generated/operation-contract'

export type { QRLoginStatus }
export function getQRCapabilities(): Promise<ApiResponse<QRLoginCapabilities>> {
  return request({ url: '/api/v1/accounts/qr/capabilities', method: 'get' })
}
export function createQRLogin(data: QRLoginRequest): Promise<ApiResponse<QRLoginStatus>> {
  return request({ url: '/api/v1/accounts/qr', method: 'post', data })
}
export function pollQRLogin(id: string): Promise<ApiResponse<QRLoginStatus>> {
  return request({ url: `/api/v1/accounts/qr/${encodeURIComponent(id)}/poll`, method: 'post', data: {} })
}
export function cancelQRLogin(id: string): Promise<ApiResponse<QRLoginStatus>> {
  return request({ url: `/api/v1/accounts/qr/${encodeURIComponent(id)}/cancel`, method: 'post', data: {} })
}
