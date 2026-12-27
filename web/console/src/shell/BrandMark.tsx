import './brand.css'

/*
 * The phoenix, wings up and its tail a flame. The favicons in public/ draw the
 * same shape at a third again the size, and the alert one adds a red dot.
 *
 * It is decoration, so it stays out of the accessibility tree: the link around
 * it already says where it goes.
 */
export function BrandMark() {
  return (
    <span className="brand-mark" aria-hidden="true">
      <svg viewBox="0 0 16 16">
        <path d="M8 1 9.3 2.7 8.9 5.2C10.6 4.6 13.6 3.2 15.6.8 15.9 3.4 15 5.2 13.9 6.2L14.9 6.3C14.4 8 13.2 9 11.9 9.4L12.5 9.9C11.5 10.8 10.3 10.9 9.4 10.6 9.5 12.4 9 14 8 15.6 7 14 6.5 12.4 6.6 10.6 5.7 10.9 4.5 10.8 3.5 9.9L4.1 9.4C2.8 9 1.6 8 1.1 6.3L2.1 6.2C1 5.2.1 3.4.4.8 2.4 3.2 5.4 4.6 7.1 5.2L6.7 2.7Z" />
      </svg>
    </span>
  )
}
