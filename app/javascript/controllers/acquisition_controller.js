import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static values = { url: String, referrer: String, view: String }

  connect() {
    if (document.documentElement.hasAttribute("data-turbo-preview")) return
    if (this.hasViewValue) this.send(this.viewValue)
  }

  capture(event) {
    this.send(event.currentTarget.dataset.acquisitionEvent)
  }

  send(event) {
    fetch(this.urlValue, {
      method: "POST", keepalive: true, credentials: "same-origin", referrerPolicy: "origin",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": document.querySelector('meta[name="csrf-token"]')?.content || "" },
      body: JSON.stringify({ event, referrer_category: this.hasReferrerValue ? this.referrerValue : undefined })
    }).catch(() => {})
  }
}
