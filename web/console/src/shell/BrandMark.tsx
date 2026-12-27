import './brand.css'

/*
 * The gold phoenix beside the name, once somebody is signed in. The sign-in
 * page and the tab show the other bird, public/phoenix-logo.jpg.
 *
 * It is decoration, so it stays out of the accessibility tree: the link around
 * it already says where it goes.
 */
export function BrandMark() {
  return (
    <span className="brand-mark" aria-hidden="true">
      <img src="/phoenix-mark.png" alt="" />
    </span>
  )
}
