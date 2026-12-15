import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["source", "status"]
  static values = { copiedLabel: String, manualLabel: String }

  async copy() {
    const text = this.sourceTarget.value ?? this.sourceTarget.textContent
    try {
      await navigator.clipboard.writeText(text.trim())
    } catch (error) {
      if (!this.hasManualLabelValue || (navigator.clipboard && error.name !== "NotAllowedError")) throw error

      window.getSelection().selectAllChildren(this.sourceTarget)
      this.statusTarget.classList.remove("visually-hidden")
      this.statusTarget.textContent = this.manualLabelValue
      return
    }

    this.statusTarget.classList.add("visually-hidden")
    this.statusTarget.textContent = this.copiedLabelValue
  }
}
