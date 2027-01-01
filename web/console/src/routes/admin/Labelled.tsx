import { cloneElement, useId } from 'react'
import type { ReactElement } from 'react'

/** A control with its name above it, and what the number means under it —
 *  outside the label, so the name stays the name and the hint is read as its
 *  description. */
export function Labelled({ label, hint, children }: { label: string; hint?: string; children: ReactElement<{ 'aria-describedby'?: string }> }) {
  const id = useId()
  return (
    <div className="field field-stacked">
      <label className="field field-stacked">
        <span className="field-label">{label}</span>
        {hint ? cloneElement(children, { 'aria-describedby': id }) : children}
      </label>
      {hint && (
        <span className="admin-rule-hint" id={id}>
          {hint}
        </span>
      )}
    </div>
  )
}
