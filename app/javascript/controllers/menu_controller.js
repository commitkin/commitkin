import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["panel", "openIcon", "closeIcon"]

  toggle() {
    const open = this.panelTarget.hidden
    this.panelTarget.hidden = !open
    this.openIconTarget.toggleAttribute("hidden", open)
    this.closeIconTarget.toggleAttribute("hidden", !open)
  }
}
