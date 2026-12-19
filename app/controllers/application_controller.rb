class ApplicationController < ActionController::Base
  include Authentication
  include AnalyticsPreferences
  include GitHubAccess
  # Only allow modern browsers supporting webp images, web push, badges, import maps, CSS nesting, and CSS :has.
  allow_browser versions: :modern, block: -> { self.response = ErrorsController.page(406) }

  # Changes to the importmap will invalidate the etag for HTML responses
  stale_when_importmap_changes
end
