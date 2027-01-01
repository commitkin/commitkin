# Pin npm packages by running ./bin/importmap

pin "application"
pin "appsignal"
pin "web_analytics"
pin "posthog-js", preload: false # @1.469.0 dist/module.slim.no-external.js
pin "local-time", to: "local-time.es2017-esm.js"
pin "@hotwired/turbo-rails", to: "turbo.min.js"
pin "@hotwired/stimulus", to: "stimulus.min.js"
pin "@hotwired/stimulus-loading", to: "stimulus-loading.js"
pin_all_from "app/javascript/controllers", under: "controllers"
pin "@appsignal/browser", to: "@appsignal--browser.js" # @1.0.0-beta.12
