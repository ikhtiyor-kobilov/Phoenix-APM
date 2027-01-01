import { existsSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'

import { expect, it } from 'vitest'

import { glob } from '../test/glob'

const root = `${process.cwd()}/src/`
const read = (file: string) => readFileSync(`${root}${file}`, 'utf8')

/** Which stylesheets style each class, by the class on its own. */
function classOwners() {
  const owners = new Map<string, Set<string>>()
  // styles/ and ui/ are shared on purpose: features build on what they define.
  for (const file of glob(root, '.css').filter((name) => !/^(styles|ui)\//.test(name))) {
    const css = read(file)
      .replace(/\/\*[\s\S]*?\*\//g, '')
      // What a width folds is written beside the page's other folds.
      .replace(/@media[^{]*\{(?:[^{}]*\{[^{}]*\})*[^{}]*\}/g, '')
    for (const [, selectors] of css.matchAll(/(?:^|[{};])\s*([^{};@]+)\{/g)) {
      for (const selector of selectors!.split(',').map((one) => one.trim())) {
        if (/^\.[\w-]+$/.test(selector)) owners.set(selector.slice(1), (owners.get(selector.slice(1)) ?? new Set()).add(file))
      }
    }
  }
  expect(owners.size).toBeGreaterThan(500)
  return owners
}

/** A module and everything it imports before it can render. */
function imported(file: string, seen = new Set<string>()): Set<string> {
  if (seen.has(file)) return seen
  seen.add(file)
  if (file.endsWith('.css')) return seen
  for (const [, path] of read(file).matchAll(/(?:from|import)\s+'(\.[^']+)'/g)) {
    const next = resolve(file, path!)
    if (next) imported(next, seen)
  }
  return seen
}

const resolve = (from: string, path: string) =>
  ['', '.tsx', '.ts', '/index.ts', '/index.tsx'].map((end) => join(dirname(from), path) + end).find((one) => /\.\w+$/.test(one) && existsSync(`${root}${one}`))

/*
 * A route's stylesheet stays loaded after the route is left. Two features that
 * each styled `.timeline-event` or `.problem` therefore restyled one another,
 * depending on which page had been opened first.
 */
it('a class is styled by one feature, not by two', () => {
  expect([...classOwners()].filter(([, files]) => files.size > 1).map(([name, files]) => `${name}: ${[...files].join(', ')}`)).toEqual([])
})

/* The same accident the other way round: the audit log's filters looked right
   only to somebody who had opened the users page first. */
it('a page loads the stylesheet of every class it uses', () => {
  const owners = classOwners()
  const shell = imported('main.tsx')
  const pages = glob(root, '.tsx').flatMap((file) =>
    [...read(file).matchAll(/import\('(\.[^']+)'\)/g)].map(([, path]) => resolve(file, path!)!),
  )
  expect(pages.length).toBeGreaterThan(40)

  const bare = new Set<string>()
  for (const page of pages) {
    const loaded = imported(page)
    for (const file of [...loaded].filter((name) => name.endsWith('.tsx') && !shell.has(name))) {
      for (const [, plain, computed] of read(file).matchAll(/className=(?:"([^"]+)"|\{([^}]*)\})/g)) {
        const names = plain ?? [...computed!.matchAll(/['`]([^'`]*)['`]/g)].map(([, text]) => text).join(' ')
        for (const name of names.split(/\s+/)) {
          const styles = [...(owners.get(name) ?? [])]
          if (styles.length > 0 && !styles.some((sheet) => loaded.has(sheet) || shell.has(sheet))) bare.add(`${file} .${name}: ${styles.join(', ')}`)
        }
      }
    }
  }
  expect([...bare]).toEqual([])
})
