import { readFileSync, statSync } from 'node:fs'

import { render } from '@testing-library/react'
import { expect, it } from 'vitest'

import { BrandMark } from './BrandMark'

it('shows a picture that ships, and so do the tab and the sign-in page', () => {
  const { container } = render(<BrandMark />)
  expect(container.querySelector('.brand-mark')?.getAttribute('aria-hidden')).toBe('true')

  expect(readFileSync('index.html', 'utf8')).toContain('href="/favicon.png"')
  expect(container.querySelector('img')?.getAttribute('src')).toBe('/phoenix-login.png')
  for (const picture of ['/favicon.png', '/favicon-alert.png', '/phoenix-login.png']) {
    expect(statSync(`public${picture}`).size, picture).toBeGreaterThan(1000)
  }
})
