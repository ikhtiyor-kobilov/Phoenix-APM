import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { LoggedErrors } from './LoggedErrors'

function line(body: string, pattern: string, at = '2026-12-31T10:00:00Z') {
  return { timestamp: at, service: 'checkout', level: 'error', body, pattern_hash: pattern }
}

function stubLogs(lines: unknown, status = 200) {
  const urls: string[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      urls.push(String(input))
      return { ok: status < 400, status, statusText: String(status), json: async () => (status < 400 ? { lines } : { error: { code: 'forbidden', message: 'no logs' } }) } as Response
    }),
  )
  return urls
}

function renderErrors() {
  return render(
    <MemoryRouter>
      <LoggedErrors service="checkout" from="2026-12-31T09:00:00Z" to="2026-12-31T10:00:00Z" env="production" otherwise={<p>we do not know</p>} />
    </MemoryRouter>,
  )
}

afterEach(() => vi.unstubAllGlobals())

describe('LoggedErrors', () => {
  it('quotes the log in place of "we do not know", each kind of line once', async () => {
    const urls = stubLogs([
      line('payment 17 declined', 'a'),
      line('payment 16 declined', 'a'),
      line('pool exhausted', 'b'),
    ])
    renderErrors()

    expect(await screen.findByText('payment 17 declined')).toBeInTheDocument()
    expect(screen.getByText('pool exhausted')).toBeInTheDocument()
    expect(screen.queryByText('payment 16 declined')).not.toBeInTheDocument()
    expect(screen.queryByText('we do not know')).not.toBeInTheDocument()

    const asked = new URL(urls[0]!, 'http://x').searchParams
    expect(Object.fromEntries(asked)).toMatchObject({ service: 'checkout', level: 'error', env: 'production', from: '2026-12-31T09:00:00Z', to: '2026-12-31T10:00:00Z' })
    expect(screen.getByRole('link')).toHaveAttribute('href', expect.stringContaining('/logs?service=checkout&level=error&range=abs'))
  })

  // storefront and order-api, 2026-12-29: a servlet container ends its line at
  // "with root cause" and leaves the cause itself to the attributes.
  it('names the exception a line leaves to its attributes, and tells two of them apart', async () => {
    const body = 'Servlet.service() threw exception [Request processing failed] with root cause'
    stubLogs([
      { ...line(body, 'a'), attributes: { 'exception.type': 'java.sql.SQLTransientConnectionException', 'exception.message': 'shop-pool - Connection is not available' } },
      { ...line(body, 'a'), attributes: { 'exception.type': 'java.net.http.HttpTimeoutException' } },
      { ...line('TypeError: x is undefined', 'b'), attributes: { 'exception.type': 'TypeError', 'exception.message': 'x is undefined' } },
    ])
    renderErrors()

    expect(await screen.findByText('java.sql.SQLTransientConnectionException: shop-pool - Connection is not available')).toBeInTheDocument()
    expect(screen.getByText('java.net.http.HttpTimeoutException')).toBeInTheDocument()
    // Already in the line: said once.
    expect(screen.getAllByText(/x is undefined/)).toHaveLength(1)
  })

  it.each([
    ['nothing was logged', null, 200],
    ['only blank lines were', [line('  ', 'a')], 200],
    ['the reader may not see logs', null, 403],
  ])('says what the page said before when %s', async (_, lines, status) => {
    stubLogs(lines, status)
    renderErrors()
    expect(await screen.findByText('we do not know')).toBeInTheDocument()
  })

  it('asks for nothing when no service is named: the whole estate is not an answer', async () => {
    const urls = stubLogs([line('someone else failed', 'a')])
    render(
      <MemoryRouter>
        <LoggedErrors service={undefined} from="a" to="b" otherwise={<p>we do not know</p>} />
      </MemoryRouter>,
    )
    expect(await screen.findByText('we do not know')).toBeInTheDocument()
    expect(urls).toEqual([])
  })
})
