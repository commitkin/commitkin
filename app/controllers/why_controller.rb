class WhyController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    expires_in 10.minutes, public: true unless authenticated? || Rails.configuration.x.posthog_project_token.present?
  end
end
