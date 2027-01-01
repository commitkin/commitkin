let client
let loading
let page

function allowed({ optOut, pause }) {
  return !document.cookie.split(";").some(cookie => {
    const name = cookie.trimStart().split("=", 1)[0]
    return name === optOut || name === pause
  })
}

// Build the payload from the departing or arriving page, never from the SDK's raw URL and referrer.
function beforeSend({ event, uuid, timestamp, properties }) {
  if (!properties.commitkin_page || !["$pageview", "$pageleave"].includes(event)) return null

  const { canonical, source } = properties.commitkin_page
  const url = new URL(canonical)
  const fields = {
    token: properties.token,
    distinct_id: properties.distinct_id,
    $cookieless_mode: properties.$cookieless_mode,
    $raw_user_agent: properties.$raw_user_agent,
    $process_person_profile: false,
    $host: url.host,
    $pathname: url.pathname,
    $current_url: url.origin + url.pathname
  }
  if (source) {
    const outreach = source === "github-outreach"
    fields.$referring_domain = outreach ? "github.com" : source
    fields.$referrer = `https://${fields.$referring_domain}/`
    if (outreach) {
      fields.utm_source = "github"
      fields.utm_campaign = source
    }
  }
  return { event, uuid, timestamp, properties: fields }
}

function initialize(posthog, { token, host }) {
  return posthog.init(token, {
    api_host: host,
    cookieless_mode: "always",
    person_profiles: "never",
    persistence: "memory",
    autocapture: false,
    capture_pageview: false,
    capture_pageleave: false,
    capture_performance: false,
    disable_session_recording: true,
    disable_surveys: true,
    disable_external_dependency_loading: true,
    advanced_disable_flags: true,
    save_campaign_params: false,
    save_referrer: false,
    request_batching: false,
    before_send: beforeSend
  })
}

async function capture(event, visit) {
  const timestamp = new Date()
  if (!allowed(visit)) return

  try {
    // Awaiting the same import keeps completed visits in order, even after Turbo replaces the page.
    if (!client) {
      loading ||= import("posthog-js")
      const { default: posthog } = await loading
      if (!allowed(visit)) return
      client ||= initialize(posthog, visit)
    }
    if (event === "$pageleave" && !visit.sent) return

    const { canonical, source } = visit
    const result = client.capture(event, { commitkin_page: { canonical, source } },
      { timestamp, transport: "sendBeacon", send_instantly: true })
    if (event === "$pageview") visit.sent = Boolean(result)
  } catch {
    console.warn("Web analytics unavailable")
  }
}

function leave() {
  if (page) capture("$pageleave", page)
  page = null
}

function visit() {
  if (document.documentElement.hasAttribute("data-turbo-preview")) return

  const settings = document.querySelector('meta[name="posthog"]')
  // Back and Forward between fragments can replace the entire body on the same page.
  const path = location.pathname + location.search
  if (settings && page?.path === path) return
  leave()
  if (!settings) return

  const { optOut, pause, source, host } = settings.dataset
  const canonical = document.querySelector('link[rel="canonical"]').href
  page = { path, optOut, pause, source, host, token: settings.content, canonical }
  capture("$pageview", page)
}

document.addEventListener("turbo:load", visit)
window.addEventListener("pagehide", leave)
window.addEventListener("pageshow", event => { if (event.persisted) visit() })
