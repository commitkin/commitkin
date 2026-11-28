require_relative "boot"

require "rails/all"

# Require the gems listed in Gemfile, including any gems
# you've limited to :test, :development, or :production.
Bundler.require(*Rails.groups)

module Commitkin
  VERSION = "0.1.0"

  class Application < Rails::Application
    # Initialize configuration defaults for originally generated Rails version.
    config.load_defaults 8.0

    # Please, add to the `ignore` list any other `lib` subdirectories that do
    # not contain `.rb` files, or that should not be reloaded or eager loaded.
    # Common ones are `templates`, `generators`, or `middleware`, for example.
    config.autoload_lib(ignore: %w[assets tasks])

    # Configuration for the application, engines, and railties goes here.
    #
    # These settings can be overridden in specific environments using the files
    # in config/environments, which are processed later.
    #
    # config.time_zone = "Central Time (US & Canada)"
    # config.eager_load_paths << Rails.root.join("extras")

    config.generators do |g|
      g.orm :active_record, primary_key_type: :uuid
    end

    config.after_initialize do
      # PostHog requires an API key to initialize. During Docker builds, asset precompilation
      # runs with SECRET_KEY_BASE_DUMMY=1 which allows Rails to boot without real credentials.
      # Without this guard, the build fails because PostHog raises an error for missing API key.
      if Rails.application.credentials.dig(:posthog, :api_key)
        Rails.event.subscribe(PosthogEventSubscriber.new) { |event| event[:payload].is_a?(Hash) && event[:payload].key?(:distinct_id) }
      end
    end

    if Rails.env.local?
      # Keep encrypted development tokens usable across restarts with this checkout's local Rails secret.
      generator = ActiveSupport::KeyGenerator.new(config.secret_key_base)
      config.active_record.encryption.primary_key = generator.generate_key("commitkin primary", 32).unpack1("H*")
      config.active_record.encryption.deterministic_key = generator.generate_key("commitkin deterministic", 32).unpack1("H*")
      config.active_record.encryption.key_derivation_salt = generator.generate_key("commitkin salt", 32).unpack1("H*")
    end

    config.active_storage.variant_processor = :disabled

    config.x.github_app.id = Integer(ENV.fetch("GITHUB_APP_ID", "0"))
    config.x.github_app.client_id = ENV["GITHUB_APP_CLIENT_ID"]
    config.x.compatibility_origin = ENV.fetch("COMMITKIN_ORIGIN", "https://app.commitkin.com")
    config.x.authentication_cookie_name = RailsWorktree.suffixed(:commitkin_checks_session)
  end
end
