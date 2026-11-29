Rails.application.routes.draw do
  get "up" => "rails/health#show", as: :rails_health_check
  post "/webhooks/github", to: "webhooks#github"
  get "/login", to: "sessions#new", as: :login
  delete "/logout", to: "sessions#destroy", as: :logout
  match "/auth/github/callback", to: "sessions#create", via: %i[get post]
  get "/auth/failure", to: "sessions#failure"
  resources :installations, only: :index
  resource :cli_token, only: [ :create, :destroy ]
  get "/api/cli/consumers", to: "cli_discovery#show"
  get "/cli", to: "cli#show", as: :cli
  get "/runner/downloads", to: redirect("/cli")
  get "/runner/releases/:digest/commitkin-:platform", to: ->(env) { RunnerRelease.serve(env) }, as: :runner_binary, format: false,
    constraints: { digest: /[0-9a-f]{64}/, platform: /(?:darwin|linux)-(?:arm64|amd64)/ }
  resources :enrollments, only: [ :create, :show, :update, :destroy ]
  resources :libraries, only: :create
  resources :consumers, only: [ :update, :destroy ]
  resources :comparisons, only: :show, path: "runs" do
    post :approve, on: :member
  end
  get "/runner/workflow", to: "runner#workflow"
  post "/runner/:id/inputs", to: "runner#inputs"
  post "/runner/:id/heartbeat", to: "runner#heartbeat"
  post "/runner/:id/result", to: "runner#result"
  root "home#show"
end
