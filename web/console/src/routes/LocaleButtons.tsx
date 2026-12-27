import { useI18n } from '../i18n/I18nProvider'
import { LOCALE_NAMES } from '../i18n/i18n'
import { IGNORE_ATTR } from '../login-graph/GraphBackdrop'

/** The language buttons of the two pages outside the shell, sign-in and
 *  invitation. All of them in view, by code: somebody who cannot read the
 *  page has to find theirs without reading it. The full name is the tooltip. */
export function LocaleButtons() {
  const { t, locale, setLocale, locales } = useI18n()
  return (
    <div className="login-locales login-enter" role="group" aria-label={t('shell.language')} {...{ [IGNORE_ATTR]: '' }}>
      {locales.map((code) => (
        <button
          key={code}
          type="button"
          title={LOCALE_NAMES[code]}
          aria-pressed={locale === code}
          onClick={() => setLocale(code)}
        >
          {code.toUpperCase()}
        </button>
      ))}
    </div>
  )
}
