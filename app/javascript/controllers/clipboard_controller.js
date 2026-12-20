import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["source", "status", "preview", "ready", "confirmation"]
  static values = { copiedLabel: String, manualLabel: String, preserveWhitespace: Boolean }

  #manualCopy = false
  #resetTimer

  connect() {
    if (this.hasConfirmationTarget) this.#resetConfirmation()
  }

  disconnect() {
    clearTimeout(this.#resetTimer)
  }

  async copy() {
    const text = this.sourceTarget.value ?? this.sourceTarget.textContent
    try {
      await navigator.clipboard.writeText(this.preserveWhitespaceValue ? text : text.trim())
    } catch (error) {
      if (this.hasConfirmationTarget) this.#resetConfirmation()
      if (!this.hasManualLabelValue || (navigator.clipboard && error.name !== "NotAllowedError")) throw error

      if (this.hasPreviewTarget) {
        this.previewTarget.hidden = true
        this.sourceTarget.hidden = false
      }
      if (this.sourceTarget instanceof HTMLInputElement) {
        this.sourceTarget.focus()
        this.sourceTarget.select()
      } else {
        this.#manualCopy = true
        window.getSelection().selectAllChildren(this.sourceTarget)
      }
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
    if (this.hasConfirmationTarget) {
      clearTimeout(this.#resetTimer)
      this.readyTarget.hidden = true
      this.confirmationTarget.hidden = false
      this.#resetTimer = setTimeout(() => this.#resetConfirmation(), 2000)
    }
  }

  #resetConfirmation() {
    clearTimeout(this.#resetTimer)
    this.readyTarget.hidden = false
    this.confirmationTarget.hidden = true
    this.statusTarget.textContent = ""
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
