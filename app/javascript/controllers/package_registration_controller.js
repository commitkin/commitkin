import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["ecosystem", "rubyName", "manifest"]

  connect() {
    this.refresh()
  }

  refresh() {
    const defaults = { php: "composer.json", rust: "Cargo.toml", go: "go.mod", npm: "package.json", python: "pyproject.toml" }
    const ecosystem = this.ecosystemTarget.value
    this.rubyNameTarget.hidden = ecosystem !== "rubygems"
    const manifest = this.manifestTarget
    if (!manifest.value || Object.values(defaults).includes(manifest.value)) {
      manifest.value = defaults[ecosystem] || ""
    }
  }
}
