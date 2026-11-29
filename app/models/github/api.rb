module GitHub
  module API
    USER_AGENT = "Commitkin"

    # Octokit modifies the options it is given, so each client gets its own copy.
    def self.connection_options
      { request: { open_timeout: 5, timeout: 20 } }
    end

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
