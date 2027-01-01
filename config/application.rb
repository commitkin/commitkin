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
    config.load_defaults 8.1

    # ShowExceptions sits outside the normal CSP middleware.
    config.exceptions_app = ActionDispatch::ContentSecurityPolicy::Middleware.new(->(env) { ErrorsController.call(env) })

    # The once autoloader resolves MCPRequestLimit before config/initializers runs.
    ActiveSupport::Inflector.inflections(:en) { |inflect| inflect.acronym "MCP" }
    config.autoload_once_paths << root.join("app/middleware").to_s
    initializer "commitkin.middleware" do |app|
      if app.config.force_ssl
        app.config.middleware.insert_after ActionDispatch::SSL, PublicHosts
      else
        app.config.middleware.insert_before 0, PublicHosts
      end
      app.config.middleware.insert_after PublicHosts, MCPRequestLimit
      app.config.middleware.insert_after ActionDispatch::RemoteIp, ValidateRemoteIp
    end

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

    if Rails.env.local? && Rails.application.credentials.dig(:active_record_encryption, :primary_key).blank?
      # Keyless demo checkouts and CI derive stable local keys.
      generator = ActiveSupport::KeyGenerator.new(config.secret_key_base)
      config.active_record.encryption.primary_key = generator.generate_key("commitkin primary", 32).unpack1("H*")
      config.active_record.encryption.deterministic_key = generator.generate_key("commitkin deterministic", 32).unpack1("H*")
      config.active_record.encryption.key_derivation_salt = generator.generate_key("commitkin salt", 32).unpack1("H*")
    end

    config.x.setup_recipe_publisher_github_ids = ENV.fetch("SETUP_RECIPE_PUBLISHER_GITHUB_IDS", "")
      .split(",").map(&:strip).select { |id| id.match?(/\A[1-9]\d*\z/) }.freeze

    config.x.mcp_connected = ENV.fetch("MCP_CONNECTED", "true") == "true"
    config.x.compatibility_origin = "https://app.commitkin.com"
    config.x.appsignal_frontend_key = nil
    config.x.analytics_enabled = Rails.env.local?
    config.x.posthog_project_token = nil
    config.x.posthog_ingestion_host = nil
    config.x.signup_notifications.recipient = nil
    config.x.source_url = "https://github.com/commitkin/commitkin"
    config.x.docs_url = "#{config.x.source_url}/blob/master/DOCS.md"

    # Shared field partials render their own error state.
    config.action_view.field_error_proc = ->(html, _instance) { html }
    config.x.authentication_cookie_name = Railtree.suffixed(:commitkin_session)
    config.x.analytics_cookie_name = Railtree.suffixed(:commitkin_analytics)
  end
end
