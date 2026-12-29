class PublicGoSymbolGapJob < ApplicationJob
  limits_concurrency key: ->(library, **) { library.id }, on_conflict: :discard
  discard_on ActiveRecord::RecordNotFound
  retry_on(*Octokit::RATE_LIMITED_ERRORS, Octokit::ServerError, Faraday::ConnectionFailed, Faraday::TimeoutError, wait: :polynomially_longer)

  def perform(library, symbols:)
    library.lookup_symbol_gaps!(symbols)
  end
end
