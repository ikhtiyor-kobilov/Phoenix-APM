import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { I18nProvider } from '../i18n/I18nProvider'
import { QueryProvider } from '../state/query'
import { AppSwitch, appInitials } from './AppSwitch'

describe('appInitials', () => {
  it('takes two letters, skipping what is not one, one from each end of a name with words', () => {
    expect(appInitials('bugshop')).toBe('BU')
    expect(appInitials('bugshop-java')).toBe('BJ')
    expect(appInitials('my-shop')).toBe('MS')
    expect(appInitials('ödeme')).toBe('ÖD')
    expect(appInitials('--')).toBe('··')
  })
})

describe('the application picker', () => {
  afterEach(() => vi.unstubAllGlobals())

  const body = {
    applications: [
      { name: 'shop', services: ['cart', 'checkout'] },
      { name: 'legacy', services: ['old-api'] },
    ],
    unassigned: ['cron'],
    quiet: ['cart', 'cron', 'old-api'],
  }

  async function names(path: string): Promise<(string | null)[]> {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: true, status: 200, statusText: '200', json: async () => body })) as unknown as typeof fetch)
    render(
      <MemoryRouter initialEntries={[path]}>
        <I18nProvider initial="en">
          <QueryProvider>
            <AppSwitch />
          </QueryProvider>
        </I18nProvider>
      </MemoryRouter>,
    )
    const picker = screen.getByRole('combobox')
    await waitFor(() => expect(picker).toBeEnabled())
    await userEvent.click(picker)
    return (await screen.findAllByRole('option')).map((option) => option.textContent)
  }

  it('leaves out an application where everything stopped', async () => {
    expect(await names('/applications')).toEqual(['All applications', 'shop'])
  })

  it('lists them with the switch on', async () => {
    expect(await names('/applications?stopped=1')).toEqual(['All applications', 'shop', 'legacy', 'Unassigned'])
  })

  it('keeps the open application, stopped or not', async () => {
    expect(await names('/applications/legacy?app=legacy')).toEqual(['All applications', 'shop', 'legacy'])
  })
})
