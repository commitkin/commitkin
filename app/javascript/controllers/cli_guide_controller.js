import { Controller } from "@hotwired/stimulus"

export default class extends Controller {
  static targets = ["link", "topic"]

  connect() {
    this.refresh()
  }

  skipToContent(event) {
    if (!event.target.matches(".skip-link")) return

    // The fragment identifies the topic when the browser restores this page.
    event.preventDefault()
    document.getElementById("main").focus()
    this.element.scrollIntoView()
  }

  refresh() {
    const destination = document.getElementById(window.location.hash.slice(1))
    const active = this.topicTargets.find(topic => topic.contains(destination)) || this.topicTarget

    for (const topic of this.topicTargets) {
      topic.hidden = topic !== active
    }

    for (const link of this.linkTargets) {
      if (active.contains(document.getElementById(link.hash.slice(1)))) {
        link.setAttribute("aria-current", "location")
      } else {
        link.removeAttribute("aria-current")
      }
    }

    // The browser may have tried to reach the anchor while its topic was hidden.
    if (active.contains(destination)) destination.scrollIntoView({ behavior: "instant" })
  }
}
