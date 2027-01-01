// Configure your import map in config/importmap.rb. Read more: https://github.com/rails/importmap-rails
import "appsignal"
import "@hotwired/turbo-rails"
import "web_analytics"
import "controllers"
import LocalTime from "local-time"

LocalTime.start()
document.addEventListener("turbo:morph", () => LocalTime.run())
