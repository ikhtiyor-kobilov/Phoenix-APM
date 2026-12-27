import './brand.css'

/*
 * The gold phoenix beside the name, once somebody is signed in. The sign-in
 * page shows a bird of its own, public/phoenix-login.png.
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
