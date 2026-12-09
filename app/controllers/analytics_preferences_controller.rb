class AnalyticsPreferencesController < ApplicationController
  allow_unauthenticated_access
  rate_limit to: 60, within: 1.minute

  def create
    return head :not_found unless Rails.configuration.x.analytics_enabled

    choice = params.expect(:choice)
    return head :bad_request unless %w[allow decline].include?(choice)

    remember_analytics_choice(choice == "decline")
    redirect_to privacy_path(anchor: "analytics"), status: :see_other
  end
end
