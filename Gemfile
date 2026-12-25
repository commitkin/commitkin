source "https://rubygems.org", cooldown: 3

# Bundle edge Rails instead: gem "rails", github: "rails/rails", branch: "main"
gem "rails", "~> 8.1.0"
# Isolated databases, cookies, and URLs per Git worktree [https://rubygems.org/gems/railtree]
gem "railtree", "~> 0.2.0"
# The modern asset pipeline for Rails [https://github.com/rails/propshaft]
gem "propshaft"
# Use postgresql as the database for Active Record
gem "pg", "~> 1.1"
# GitHub API client
gem "faraday-retry"
gem "octokit"
# Parse Cargo, uv and pyproject TOML during discovery
gem "toml-rb", ">= 6.0"
# JWT helper for GitHub App authentication
gem "jwt"
gem "mcp", "~> 1.14.0"
gem "doorkeeper", "~> 5.9.10"
# Use the Puma web server [https://github.com/puma/puma]
gem "puma", ">= 5.0"
# Use JavaScript with ESM import maps [https://github.com/rails/importmap-rails]
gem "importmap-rails"
gem "local_time", "~> 3.0.3"
# Hotwire's SPA-like page accelerator [https://turbo.hotwired.dev]
gem "turbo-rails"
# Hotwire's modest JavaScript framework [https://stimulus.hotwired.dev]
gem "stimulus-rails"
# Icon library [https://github.com/Rails-Designer/rails_icons]
gem "rails_icons"
# Read-only, JSON-printing `bin/rails query`, backported until Rails 8.2 ships it [https://github.com/lazaronixon/rails-query-command]
gem "rails-query-command"

# Windows does not include zoneinfo files, so bundle the tzinfo-data gem
gem "tzinfo-data", platforms: %i[ windows jruby ]

# Use the database-backed adapters for Rails.cache, Active Job, and Action Cable
gem "solid_cache"
gem "solid_queue"
gem "solid_cable"

# Reduces boot times through caching; required in config/boot.rb
gem "bootsnap", require: false

# Deploy this application anywhere as a Docker container [https://kamal-deploy.org]
gem "kamal", require: false

# Add HTTP asset caching/compression and X-Sendfile acceleration to Puma [https://github.com/basecamp/thruster/]
gem "thruster", require: false

gem "openssl"
gem "omniauth"
gem "omniauth-github"
gem "strong_migrations"
gem "appsignal"
gem "faraday", ">= 2.0"

group :production do
  gem "cloudflare-rails"
end

group :development, :test do
  # See https://guides.rubyonrails.org/debugging_rails_applications.html#debugging-with-the-debug-gem
  gem "debug", platforms: %i[ mri windows ], require: "debug/prelude"

  # Audits gems for known security defects (use config/bundler-audit.yml to ignore issues)
  gem "bundler-audit", require: false

  # Static analysis for security vulnerabilities [https://brakemanscanner.org/]
  gem "brakeman", require: false

  # Omakase Ruby styling [https://github.com/rails/rubocop-rails-omakase/]
  gem "rubocop-rails-omakase", require: false

  # Ruby Language Server Protocol [https://github.com/Shopify/ruby-lsp]
  gem "ruby-lsp", require: false
  gem "ruby-lsp-rails", require: false
  gem "factory_bot_rails"
end

group :development do
  # Use console on exceptions pages [https://github.com/rails/web-console]
  gem "web-console"
  gem "annotaterb"
  gem "pgreset"
end

group :test do
  gem "minitest", "~> 6.1"
  gem "minitest-mock"
  # Use system testing [https://guides.rubyonrails.org/testing.html#system-testing]
  gem "capybara"
  gem "selenium-webdriver"
  gem "webmock", require: false
end
