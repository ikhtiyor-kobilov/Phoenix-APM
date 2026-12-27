import { existsSync, readFileSync } from 'node:fs'

import { render } from '@testing-library/react'
import { expect, it } from 'vitest'

import { BrandMark } from './BrandMark'

it('shows a picture that ships, and so does the tab', () => {
  const { container } = render(<BrandMark />)
  expect(container.querySelector('.brand-mark')?.getAttribute('aria-hidden')).toBe('true')

  expect(existsSync(`public${container.querySelector('img')!.getAttribute('src')}`)).toBe(true)
  expect(readFileSync('index.html', 'utf8')).toContain('href="/favicon.png"')
  for (const icon of ['favicon.png', 'favicon-alert.png']) expect(existsSync(`public/${icon}`), icon).toBe(true)
})
