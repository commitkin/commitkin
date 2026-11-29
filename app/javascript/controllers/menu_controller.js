import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["button", "panel", "openIcon", "closeIcon"]

  toggle() {
    this.#render(this.panelTarget.hidden)
  }

  close() {
    if (this.panelTarget.hidden) return

    this.#render(false)
    this.buttonTarget.focus()
  }

  #render(open) {
    this.panelTarget.hidden = !open
    this.buttonTarget.setAttribute("aria-expanded", open)
    this.openIconTarget.toggleAttribute("hidden", open)
    this.closeIconTarget.toggleAttribute("hidden", !open)
  }
}
