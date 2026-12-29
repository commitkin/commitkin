class WhyController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def show
    expires_in 10.minutes, public: true unless authenticated?
  end
end
