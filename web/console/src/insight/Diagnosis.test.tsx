import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { QueryProvider } from '../state/query'
import { Diagnosis } from './Diagnosis'

const NOTHING = { subject: 'checkout', summary: 'Nothing measurable changed.', summary_phrase: { key: 'say.reason.nothing' }, reasons: ['Nothing measurable changed.'] }
const SLOWER = { subject: 'checkout', summary: 'p95 went up.', reasons: ['p95 went up.'] }
const LINES = [{ timestamp: '2026-12-31T10:00:00Z', service: 'checkout', level: 'error', body: 'pool exhausted', pattern_hash: '1' }]

function stub(explanation: unknown, lines: unknown) {
  const urls: string[] = []
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL) => {
      const url = String(input)
      urls.push(url)
      const body = url.includes('/explain') ? explanation : url.includes('/logs?') ? { lines } : url.includes('/playbooks') ? { playbooks: [] } : {}
      return { ok: true, status: 200, statusText: 'OK', json: async () => body } as Response
    }),
  )
  return urls
}

function renderDiagnosis() {
  render(
    <MemoryRouter>
      <QueryProvider>
        <Diagnosis service="checkout" />
      </QueryProvider>
    </MemoryRouter>,
  )
}

afterEach(() => vi.unstubAllGlobals())

describe('Diagnosis', () => {
  it('quotes the log in place of "nothing changed"', async () => {
    stub(NOTHING, LINES)
    renderDiagnosis()
    expect(await screen.findByText('pool exhausted')).toBeInTheDocument()
    expect(screen.queryByText(/Nothing measurable changed/)).not.toBeInTheDocument()
  })

  it('still says nothing changed when the log has no error either', async () => {
    stub(NOTHING, [])
    renderDiagnosis()
    expect(await screen.findByText(/Nothing measurable changed/)).toBeInTheDocument()
  })

  it('adds the log to an explanation that says what moved but not which error', async () => {
    stub(SLOWER, LINES)
    renderDiagnosis()
    expect(await screen.findByText('pool exhausted')).toBeInTheDocument()
    // Its only reason is the conclusion itself: said once.
    expect(screen.getByText('p95 went up.')).toBeInTheDocument()
  })

  it('does not ask the log when the error is named', async () => {
    const urls = stub({ ...SLOWER, issue: { exception: 'TimeoutError', service: 'checkout' } }, LINES)
    renderDiagnosis()
    expect((await screen.findAllByText('p95 went up.')).length).toBeGreaterThan(0)
    expect(urls.some((url) => url.includes('/logs?'))).toBe(false)
  })
})
