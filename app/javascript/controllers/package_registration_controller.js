import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["ecosystem", "rubyName", "manifest"]
  static values = { defaults: Object }

  connect() {
    this.refresh()
  }

  refresh() {
    const defaults = this.defaultsValue
    const ecosystem = this.ecosystemTarget.value
    this.rubyNameTarget.hidden = ecosystem !== "rubygems"
    const manifest = this.manifestTarget
    if (!manifest.value || Object.values(defaults).includes(manifest.value)) {
      manifest.value = defaults[ecosystem] || ""
    }
  }
}
