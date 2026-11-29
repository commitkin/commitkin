require_relative "boot"

require "rails"
require "active_model/railtie"
require "active_job/railtie"
require "active_record/railtie"
require "action_controller/railtie"
require "action_view/railtie"
require "action_cable/engine"
require "rails/test_unit/railtie"

# Require the gems listed in Gemfile, including any gems
# you've limited to :test, :development, or :production.
Bundler.require(*Rails.groups)

module Commitkin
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

    if Rails.env.local?
      # Keep encrypted development tokens usable across restarts with this checkout's local Rails secret.
      generator = ActiveSupport::KeyGenerator.new(config.secret_key_base)
      config.active_record.encryption.primary_key = generator.generate_key("commitkin primary", 32).unpack1("H*")
      config.active_record.encryption.deterministic_key = generator.generate_key("commitkin deterministic", 32).unpack1("H*")
      config.active_record.encryption.key_derivation_salt = generator.generate_key("commitkin salt", 32).unpack1("H*")
    end

    config.x.github_app.id = Integer(ENV.fetch("GITHUB_APP_ID", "0"))
    config.x.github_app.client_id = ENV["GITHUB_APP_CLIENT_ID"]
    config.x.github_app.slug = ENV.fetch("GITHUB_APP_SLUG", "commitkin")
    config.x.compatibility_origin = ENV.fetch("COMMITKIN_ORIGIN", "https://app.commitkin.com")
    config.x.source_url = "https://github.com/commitkin/commitkin"
    config.x.docs_url = "#{config.x.source_url}/blob/master/DOCS.md"

    # Shared field partials render their own error state.
    config.action_view.field_error_proc = ->(html, _instance) { html }
    config.x.authentication_cookie_name = RailsWorktree.suffixed(:commitkin_checks_session)
  end
end
