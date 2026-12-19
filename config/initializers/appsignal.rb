# Rails keeps error subscribers across code reloads.
require_relative "../../lib/appsignal_filter"

Rails.error.subscribe(AppsignalFilter)
