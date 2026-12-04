import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["ecosystem", "rubyName"]

  connect() {
    this.refresh()
  }

  refresh() {
    this.rubyNameTarget.hidden = this.ecosystemTarget.value !== "rubygems"
  }
}
