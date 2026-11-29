module GitHub
  module API
    USER_AGENT = "Commitkin"
    OPEN_TIMEOUT_SECONDS = 5
    REQUEST_TIMEOUT_SECONDS = 20

    # Treats a missing or forbidden resource as absent. Rate limiting still raises, which matters
    # because Octokit::TooManyRequests is a subclass of Octokit::Forbidden.
    def self.unless_denied(fallback = nil)
      yield
    rescue Octokit::TooManyRequests
      raise
    rescue Octokit::NotFound, Octokit::Forbidden
      fallback
    end
  end
end
