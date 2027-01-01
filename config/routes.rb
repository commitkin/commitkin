Rails.application.routes.draw do
  get "up" => "rails/health#show", as: :rails_health_check
  root "home#show"
  get "findings/cobra-boa", to: "findings#cobra_boa", as: :cobra_boa, format: false
  resources :findings, only: %i[index show]
  resources :setup_recipes, only: %i[index show]
  get "/mcp-server", to: "mcp_guide#show", as: :mcp_guide
  get "why", to: "why#show"
  get "privacy", to: "privacy#show"
  get "terms", to: "terms#show"
  get "sitemap", to: "sitemaps#show", defaults: { format: :xml }
  get "robots", to: "robots#show", defaults: { format: :text }

  PublicHosts::LEGACY_BLOG_PATHS.each do |path|
    get path, to: redirect { |_params, request| [ "/why", request.query_string.presence ].compact.join("?") }, format: false
  end

  resource :analytics_preference, only: :create
  resources :analytics_events, only: :create

  resource :account, only: :show
  resources :erasures, only: %i[create show]
  resource :session, only: %i[new destroy]
  get "/auth/github/callback", to: "sessions#create"
  if Rails.env.development?
    post "/auth/developer", to: "sessions#developer"
    get "/auth/developer/callback", to: "sessions#create"
  end
  get "/auth/failure", to: "sessions#failure"

  resources :libraries, path: "packages", only: %i[index show new create] do
    resource :public_discovery, only: :create, module: :libraries
    resources :public_consumer_suggestions, only: :destroy, module: :libraries
    resources :ecosystem_suites, only: %i[create destroy], module: :libraries
    resources :ecosystem_schedules, only: %i[create destroy], module: :libraries
    resource :ecosystem_import, only: :create, module: :libraries
    resources :notification_channels, only: %i[create destroy], module: :libraries
    resources :ecosystem_runs, only: :create, module: :libraries
  end
  resources :consumers, only: :show do
    resource :verification, only: %i[create destroy], module: :consumers
  end
  resources :enrollments, only: %i[index show new create destroy] do
    resource :producer_approval, only: :create, module: :enrollments
    resource :consent, only: :update, module: :enrollments
  end
  resources :comparisons, only: %i[index show], path: "runs" do
    resource :approval, only: :create, module: :comparisons
    resource :retry, only: :create, module: :comparisons
  end

  get "/cli", to: "cli#show", as: :cli
  get "/install.sh", to: "cli#install", as: :cli_installer, format: false
  get "/cli/login", to: "cli_logins#new", as: :cli_login
  post "/cli/login/review", to: "cli_logins#review", as: :review_cli_login
  post "/cli/login", to: "cli_logins#create"
  delete "/cli/devices/:id", to: "cli_logins#destroy", as: :cli_device

  match "/mcp/public", to: "mcp#catalog", via: %i[get post delete]
  if Rails.configuration.x.mcp_connected
    match "/mcp", to: "mcp#connected", via: %i[get post delete]
    get "/.well-known/oauth-protected-resource/mcp", to: "mcp_metadata#resource"
    get "/.well-known/oauth-authorization-server", to: "mcp_metadata#issuer"
    post "/oauth/register", to: "mcp_registrations#create"
    get "/oauth/authorize", to: "mcp_authorizations#new"
    post "/oauth/authorize", to: "mcp_authorizations#create"
    post "/oauth/token", to: "mcp_tokens#create"
  end
  post "/oauth/revoke", to: "mcp_tokens#revoke"
  resources :mcp_connections, only: %i[update destroy]

  # Machine endpoints: GitHub webhooks, the CLI, and the runner in GitHub Actions.
  post "/webhooks/github", to: "webhooks#github"
  post "/api/cli/device/code", to: "cli_devices#create"
  post "/api/cli/device/token", to: "cli_devices#token"
  get "/api/cli/session", to: "cli_sessions#show"
  delete "/api/cli/session", to: "cli_sessions#destroy"
  get "/api/cli/investigations", to: "cli_investigations#show"
  get "/api/cli/consumers", to: "cli_discovery#show"
  get "/api/cli/setup_recipes", to: "cli_setup_recipes#index"
  post "/api/cli/setup_recipes/import", to: "cli_setup_recipes#create"
  get "/api/setup_recipes", to: "api/setup_recipes#index", as: :api_setup_recipes
  get "/api/setup_recipes/:id", to: "api/setup_recipes#show", as: :api_setup_recipe
  get "/runner/workflow", to: "runner#workflow"
  get "/runner/releases/:digest/commitkin-:platform", to: ->(env) { RunnerRelease.serve(env) }, as: :runner_binary, format: false,
    constraints: { digest: /[0-9a-f]{64}/, platform: /(?:darwin|linux)-(?:arm64|amd64)/ }
  post "/runner/:id/inputs", to: "runner#inputs"
  post "/runner/:id/heartbeat", to: "runner#heartbeat"
  post "/runner/:id/result", to: "runner#result"
end
