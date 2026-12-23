import { init, setRouteTemplate } from "@appsignal/browser"

const settings = () => document.querySelector('meta[name="appsignal"]')
const config = settings()

if (config) {
  init({
    key: config.content,
    endpoint: "https://appsignal-endpoint.net",
    appVersion: config.dataset.revision,
    breadcrumbs: { console: false },
    privacy: {
      redactPaths: ["/erasures/:id"],
      dom: { blockElement: ["#cli_token", "#cli-login", "#cli-devices"] }
    },
    beforeBreadcrumb: breadcrumb => breadcrumb.data?.initiator === "document" ? null : breadcrumb
  })

  const reportRoute = () => setRouteTemplate(settings()?.dataset.route || "/unmatched")
  reportRoute()
  document.addEventListener("turbo:load", reportRoute)
}
