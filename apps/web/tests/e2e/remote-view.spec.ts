import { test, expect } from '@playwright/test'
import type { Page } from '@playwright/test'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'

const fixtureOrigin = 'https://browseai-fixture.invalid'
const dist = fileURLToPath(new URL('../../dist/', import.meta.url))

// Serve the real production bundle without the Vite development server's
// HMR WebSocket, dependency optimization, or cross-origin rewrites.
// No request can select a file outside the fixed build directory.
async function serveViewerFixture(page: Page) {
  await page.route(/^https?:\/\/browseai-fixture\.invalid\//, async route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/browser/view' || path === '/') {
      await route.fulfill({path: join(dist, 'index.html'), contentType: 'text/html'})
    } else if (/^\/assets\/[A-Za-z0-9_.-]+\.(js|css)$/.test(path) && !path.includes('..')) {
      await route.fulfill({path: join(dist, path.slice(1)), contentType: path.endsWith('.js') ? 'text/javascript' : 'text/css'})
    } else {
      await route.fulfill({status: 404})
    }
  })
}

test('remote viewer rejects insecure or parameterized addresses', async ({page}) => {
  await serveViewerFixture(page)
  const attempts: string[] = []
  await page.routeWebSocket('**/browser/view/ws', ws => {
    attempts.push(ws.url())
    void ws.close()
  })
  await page.goto('http://browseai-fixture.invalid/browser/view')
  await expect(page.getByRole('heading', {name: '远程浏览器 · noVNC'})).toBeVisible()
  await expect(page.getByRole('button', {name: '连接远程画面'})).toBeDisabled()
  await expect(page.getByRole('button', {name: '人工接管'})).toBeDisabled()
  await expect(page.getByRole('alert')).toContainText('HTTPS')
  await page.goto('https://browseai-fixture.invalid/browser/view?host=untrusted.invalid')
  await expect(page.getByRole('button', {name: '连接远程画面'})).toBeDisabled()
  expect(attempts).toEqual([])
})

// Playwright serves the built application at a synthetic HTTPS origin
// and supplies a synthetic RFB peer. This verifies the actual noVNC renderer;
// the separate Go TLS integration and privileged x11vnc tests verify transport
// and real desktop pixels. This is not a production login or a TLS test.
for (const manual of [false, true]) {
test(manual ? 'noVNC explicit control admission sends manual input and seals after disconnect' : 'noVNC renders raw framebuffer and clears it on disconnect without input', async ({page}) => {
  await serveViewerFixture(page)

  const side = 64
  const version = Buffer.from('RFB 003.008\n')
  const init = Buffer.alloc(31)
  init.writeUInt16BE(side, 0)
  init.writeUInt16BE(side, 2)
  Buffer.from([32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0]).copy(init, 4)
  init.writeUInt32BE(7, 20)
  init.write('fixture', 24)
  const frame = Buffer.alloc(16 + side * side * 4)
  frame.writeUInt16BE(1, 2)
  frame.writeUInt16BE(side, 8)
  frame.writeUInt16BE(side, 10)
  for (let i = 16; i < frame.length; i += 4) {
    frame[i] = 0x12
    frame[i + 1] = 0x68
    frame[i + 2] = 0xac
  }

  const unexpected: string[] = []
  let connected = 0
  const input: number[][] = []
  let frameSent = false
  let closed = false
  await page.routeWebSocket('**/browser/*/ws', ws => {
    connected++
    if (ws.url() !== 'wss://browseai-fixture.invalid/browser/' + (manual ? 'control' : 'view') + '/ws') {
      unexpected.push('wrong endpoint')
      void ws.close({code: 1002})
      return
    }
    let phase = 0
    let localFrameSent = false
    let pending = Buffer.alloc(0)
    const fail = (reason: string) => {
      unexpected.push(reason)
      void ws.close({code: 1002})
    }
    ws.onClose(() => {
      closed = true
      void ws.close({code: 1000})
    })
    ws.onMessage(message => {
      if (typeof message === 'string') {
        fail('text frame')
        return
      }
      pending = Buffer.concat([pending, message])
      while (pending.length) {
        if (phase < 3) {
          const expected = phase === 0 ? version : Buffer.from([1])
          if (pending.length < expected.length) return
          if (!pending.subarray(0, expected.length).equals(expected)) {
            fail('unexpected handshake')
            return
          }
          pending = pending.subarray(expected.length)
          ws.send(phase === 0 ? Buffer.from([1, 1]) : phase === 1 ? Buffer.alloc(4) : init)
          phase++
          continue
        }
        const kind = pending[0]
        let length: number
        if (kind === 0) {
          length = 20
        } else if (kind === 2) {
          if (pending.length < 4) return
          const count = pending.readUInt16BE(2)
          if (count > 64) {
            fail('oversize encoding request')
            return
          }
          length = 4 + count * 4
        } else if (kind === 3) {
          length = 10
        } else if (manual && (kind === 4 || kind === 5)) {
          length = kind === 4 ? 8 : 6
        } else {
          fail('input or unsupported message ' + kind)
          return
        }
        if (pending.length < length) return
        if (kind === 0) {
          const format = pending.subarray(4, 17)
          if (!format.equals(Buffer.from([32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16]))) {
            fail('unexpected pixel format')
            return
          }
        }
        if (kind === 4 || kind === 5) input.push(Array.from(pending.subarray(0, length)))
        pending = pending.subarray(length)
        if (kind === 3 && !localFrameSent) {
          localFrameSent = true
          frameSent = true
          ws.send(frame)
        }
      }
    })
    ws.send(version)
  })

  const browserErrors: string[] = []
  page.on('pageerror', error => browserErrors.push(error.message.slice(0, 200)))
  page.on('console', message => {
    if (message.type() === 'error' && browserErrors.length < 12) browserErrors.push(message.text().slice(0, 200))
  })
  await page.goto(fixtureOrigin + '/browser/view')
  await expect(page.getByTestId('viewer-state')).toHaveText('尚未连接')
  // Playwright 1.50 wraps WebSocketMock in a subclass. noVNC 1.7 checks
  // only own keys and the immediate prototype, not the inherited ones.
  // Expose the existing descriptors on the fixture wrapper; do not replace
  // implementations, alter RFB messages, or change the application code.
  await page.evaluate(() => {
    const proto = WebSocket.prototype
    for (const key of ['send', 'close', 'binaryType', 'onerror', 'onmessage', 'onopen', 'protocol', 'readyState']) {
      if (Object.prototype.hasOwnProperty.call(proto, key)) continue
      let parent = Object.getPrototypeOf(proto)
      while (parent) {
        const descriptor = Object.getOwnPropertyDescriptor(parent, key)
        if (descriptor) {
          Object.defineProperty(proto, key, descriptor)
          break
        }
        parent = Object.getPrototypeOf(parent)
      }
    }
  })
  expect(connected).toBe(0)
  if (manual) {
    await page.getByRole('button', {name: '人工接管', exact: true}).click()
    await expect(page.getByRole('group', {name: '人工接管确认'})).toBeVisible()
    expect(connected).toBe(0)
    await page.getByRole('button', {name: '取消申请'}).click()
    expect(connected).toBe(0)
    await page.getByRole('button', {name: '人工接管', exact: true}).click()
    await page.getByRole('button', {name: '确认申请接管'}).click()
  } else {
    await page.getByRole('button', {name: '连接远程画面'}).click()
  }
  try {
    await expect(page.getByTestId('viewer-state')).toHaveText(manual ? '已连接 · 人工接管' : '已连接 · 只读', {timeout: 15000})
  } catch (error) {
    console.error('Synthetic noVNC fixture:', {connected, frameSent, unexpected, browserErrors})
    throw error
  }
  const canvas = page.getByTestId('remote-screen').locator('canvas')
  await expect(canvas).toBeVisible()
  await expect.poll(async () => canvas.evaluate(el => {
    const context = (el as HTMLCanvasElement).getContext('2d')
    return context ? Array.from(context.getImageData(10, 10, 1, 1).data) : []
  })).toEqual([0x12, 0x68, 0xac, 255])
  expect(frameSent).toBe(true)
  await expect(page.getByRole('button', {name: '人工接管'})).toBeDisabled()
  await canvas.click()
  await page.keyboard.press('A')
  await page.keyboard.press('Enter')
  if (manual) {
    await expect.poll(() => input.some(m => m[0] === 5 && m[1] === 1)).toBe(true)
    await expect.poll(() => input.some(m => m[0] === 5 && m[1] === 0)).toBe(true)
    await expect.poll(() => input.some(m => m[0] === 4 && m[1] === 1)).toBe(true)
    await expect.poll(() => input.some(m => m[0] === 4 && m[1] === 0)).toBe(true)
  }
  if (!manual) {
    await page.getByRole('button', {name: '全屏', exact: true}).click()
    await expect.poll(() => page.evaluate(() => document.fullscreenElement !== null)).toBe(true)
    await page.getByRole('button', {name: '退出全屏'}).click()
    await expect.poll(() => page.evaluate(() => document.fullscreenElement === null)).toBe(true)
    await page.getByRole('button', {name: '刷新只读画面'}).click()
    await expect.poll(() => connected).toBe(2)
    await expect(page.getByTestId('viewer-state')).toHaveText('已连接 · 只读')
    await expect(canvas).toBeVisible()
    await page.getByRole('button', {name: '开启分屏'}).click()
    await expect(page.getByTestId('workspace-panes')).toHaveClass(/split/)
    const second = page.getByRole('heading', {name: '第二只读窗口'}).locator('../..').locator('..')
    await expect(second.getByRole('button', {name: '人工接管', exact: true})).toHaveCount(0)
    await second.getByRole('button', {name: '连接远程画面'}).click()
    await expect.poll(() => connected).toBe(3)
    await expect(second.getByTestId('viewer-state')).toHaveText('已连接 · 只读')
    await expect(second.getByTestId('remote-screen').locator('canvas')).toBeVisible()
    await expect(page.getByRole('button', {name: '关闭分屏'})).toBeDisabled()
    await second.getByRole('button', {name: '断开连接'}).click()
    await expect(second.getByTestId('viewer-state')).toHaveText('连接已断开')
    await page.getByRole('button', {name: '关闭分屏'}).click()
    await expect(page.getByTestId('viewer-state')).toHaveText('已连接 · 只读')
    await expect(canvas).toBeVisible()
  }
  await page.getByRole('button', {name: manual ? '结束接管' : '断开连接'}).click()
  await expect(page.getByTestId('viewer-state')).toHaveText('连接已断开', {timeout: 10000})
  if (manual) {
    await expect(page.getByRole('button', {name: '人工接管', exact: true})).toBeDisabled()
    await expect(page.getByRole('button', {name: '连接远程画面'})).toBeDisabled()
  }
  await expect(canvas).toHaveCount(0)
  await expect.poll(() => closed).toBe(true)
  expect(connected).toBe(manual ? 1 : 3)
  expect(unexpected).toEqual([])
})
}

test('rejected manual admission seals the page without fallback or automatic reconnect', async ({page}) => {
  await serveViewerFixture(page)
  const attempts: string[] = []
  await page.routeWebSocket('**/browser/*/ws', ws => {
    attempts.push(ws.url())
    // No successful RFB admission. The server refuses this request.
    void ws.close({code: 1008, reason: 'authorization denied'})
  })
  await page.goto(fixtureOrigin + '/browser/view')
  await page.evaluate(() => {
    const proto = WebSocket.prototype
    for (const key of ['send', 'close', 'binaryType', 'onerror', 'onmessage', 'onopen', 'protocol', 'readyState']) {
      if (Object.prototype.hasOwnProperty.call(proto, key)) continue
      let parent = Object.getPrototypeOf(proto)
      while (parent) {
        const descriptor = Object.getOwnPropertyDescriptor(parent, key)
        if (descriptor) {
          Object.defineProperty(proto, key, descriptor)
          break
        }
        parent = Object.getPrototypeOf(parent)
      }
    }
  })
  await page.getByRole('button', {name: '人工接管', exact: true}).click()
  await page.getByRole('button', {name: '确认申请接管'}).click()
  await expect(page.getByTestId('viewer-state')).toHaveText('连接失败或授权失效', {timeout: 15000})
  await expect(page.getByTestId('remote-screen').locator('canvas')).toHaveCount(0)
  await expect(page.getByRole('button', {name: '人工接管', exact: true})).toBeDisabled()
  await expect(page.getByRole('button', {name: '连接远程画面'})).toBeDisabled()
  expect(attempts).toEqual(['wss://browseai-fixture.invalid/browser/control/ws'])
})
