import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["source", "status", "preview"]
  static values = { copiedLabel: String, manualLabel: String, preserveWhitespace: Boolean }

  #manualCopy = false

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
      this.#manualCopy = true
      window.getSelection().selectAllChildren(this.sourceTarget)
      this.statusTarget.classList.remove("visually-hidden")
      this.statusTarget.textContent = this.manualLabelValue
      return
    }

    this.#manualCopy = false
    if (this.hasPreviewTarget) {
      this.previewTarget.hidden = false
      this.sourceTarget.hidden = true
    }
    this.statusTarget.classList.toggle("visually-hidden", !this.preserveWhitespaceValue)
    this.statusTarget.textContent = this.copiedLabelValue
  }

  copySelection(event) {
    const selection = window.getSelection()
    if (!this.#manualCopy || selection.rangeCount !== 1 || !event.clipboardData) return

    // Chromium drops the final newline when copying rendered text from a pre.
    const range = selection.getRangeAt(0)
    const source = this.sourceTarget
    if (!source.contains(range.commonAncestorContainer) || range.toString() !== source.textContent) return

    event.clipboardData.setData("text/plain", source.textContent)
    event.preventDefault()
  }
}
