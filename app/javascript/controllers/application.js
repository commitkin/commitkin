import { Application } from "@hotwired/stimulus"
import { captureError } from "@appsignal/browser"

const application = Application.start()

// Stimulus catches controller errors before the browser's global error listener.
const handleError = application.handleError.bind(application)
application.handleError = (error, message, detail) => {
  captureError(error)
  handleError(error, message, detail)
}

// Configure Stimulus development experience
application.debug = false
window.Stimulus   = application

export { application }
