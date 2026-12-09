import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static values = { url: String, referrer: String }

  connect() {
    if (document.documentElement.hasAttribute("data-turbo-preview")) return
    this.capture("homepage_viewed", { referrer_category: this.referrerValue })
  }

  clicked() {
    this.capture("connect_clicked")
  }

  capture(event, properties = {}) {
    fetch(this.urlValue, {
      method: "POST", keepalive: true, credentials: "same-origin", referrerPolicy: "no-referrer",
      headers: { "Content-Type": "application/json", "X-CSRF-Token": document.querySelector('meta[name="csrf-token"]')?.content || "" },
      body: JSON.stringify({ event, ...properties })
    }).catch(() => {})
  }
}
