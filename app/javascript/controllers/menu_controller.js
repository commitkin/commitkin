import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["button", "panel", "openIcon", "closeIcon"]

  toggle() {
    this.#render(this.panelTarget.hidden)
  }

  escape() {
    if (this.panelTarget.hidden) return

    this.close()
    this.buttonTarget.focus()
  }

  dismiss(event) {
    if (!this.element.contains(event.target)) this.close()
  }

  checkVisibility() {
    if (!this.buttonTarget.getClientRects().length) this.close()
  }

  close() {
    if (!this.panelTarget.hidden) this.#render(false)
  }

  #render(open) {
    this.panelTarget.hidden = !open
    this.buttonTarget.setAttribute("aria-expanded", open)
    if (this.hasOpenIconTarget) {
      this.openIconTarget.toggleAttribute("hidden", open)
      this.closeIconTarget.toggleAttribute("hidden", !open)
    }
  }
}
