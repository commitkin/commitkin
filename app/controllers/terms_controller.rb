class TermsController < ApplicationController
  allow_unauthenticated_access

  def show
    expires_in 10.minutes, public: true unless authenticated?
  end
end
