require "base64"

module GitHub
  module API
    USER_AGENT = "Commitkin"

    def self.decode_text(content)
      text = Base64.decode64(content).force_encoding(Encoding::UTF_8)
      text.valid_encoding? ? text : text.b
    end

    # Octokit modifies the options it is given, so each client gets its own copy.
    def self.connection_options
      { request: { open_timeout: 5, timeout: 20 } }
    end

    # Treats a missing or forbidden resource as absent. Rate limiting still raises, which matters
    # because Octokit::TooManyRequests and Octokit::AbuseDetected inherit from Octokit::Forbidden.
    def self.unless_denied(fallback = nil)
      yield
    rescue *Octokit::RATE_LIMITED_ERRORS
      raise
    rescue Octokit::NotFound, Octokit::Forbidden
      fallback
    end
  end
end
