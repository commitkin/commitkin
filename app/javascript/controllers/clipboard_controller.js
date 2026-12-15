import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["source", "status", "preview"]
  static values = { copiedLabel: String, manualLabel: String, preserveWhitespace: Boolean }

  async copy() {
    const text = this.sourceTarget.value ?? this.sourceTarget.textContent
    try {
      await navigator.clipboard.writeText(this.preserveWhitespaceValue ? text : text.trim())
    } catch (error) {
      if (!this.hasManualLabelValue || (navigator.clipboard && error.name !== "NotAllowedError")) throw error

      if (this.hasPreviewTarget) {
        this.previewTarget.hidden = true
        this.sourceTarget.hidden = false
      }
      window.getSelection().selectAllChildren(this.sourceTarget)
      this.statusTarget.classList.remove("visually-hidden")
      this.statusTarget.textContent = this.manualLabelValue
      return
    }

    if (this.hasPreviewTarget) {
      this.previewTarget.hidden = false
      this.sourceTarget.hidden = true
    }
    this.statusTarget.classList.toggle("visually-hidden", !this.preserveWhitespaceValue)
    this.statusTarget.textContent = this.copiedLabelValue
  }
}
