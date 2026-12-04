# Synthetic demo data for local development and PR screenshots. Every name here is fictional.
return unless Rails.env.development?

demo = User.find_or_create_by!(github_id: 14_007) do |user|
  user.login = "demo"
  user.name = "Demo maintainer"
end

def installation_for(github_id:, login:, kind:, installation_id:)
  account = GitHubAccount.find_or_create_by!(github_id:) { it.assign_attributes(login:, kind:) }
  GitHubInstallation.find_or_create_by!(github_id: installation_id) { it.account = account }
end

def repository_in(installation, github_id:, name:, private: false)
  installation.repositories.find_or_create_by!(github_id:) do |repository|
    repository.assign_attributes(name:, private:, default_branch: "main")
  end
end

def verification(consumer, status:, reason: nil, detail: nil)
  return if consumer.executions.exists?

  sha = "a" * 40
  consumer.executions.create!(kind: "verification", configuration_key: consumer.configuration_key, command: consumer.command,
    locked_version: consumer.locked_version, base_sha: sha, candidate_sha: sha, status:, reason:, workflow_run_id: rand(10**9),
    evidence: detail ? { "detail" => detail } : {}, finished_at: Time.current, created_at: 2.hours.ago)
end

acme = installation_for(github_id: 9_100_001, login: "acme", kind: "organization", installation_id: 9_200_001)
pricing = repository_in(acme, github_id: 9_300_001, name: "pricing")
storefront = repository_in(acme, github_id: 9_300_002, name: "storefront")
ledger = repository_in(acme, github_id: 9_300_003, name: "ledger", private: true)
admin_panel = repository_in(acme, github_id: 9_300_004, name: "admin-panel")

library = pricing.library || pricing.create_library!(ecosystem: "rubygems", name: "pricing", manifest_path: "pricing.gemspec")

enabled = library.consumers.find_or_create_by!(repository: storefront, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.4.1", direct: true, state: "enabled", configuration_key: SecureRandom.uuid,
    command: "bundle exec rspec spec/checkout", verified_at: 2.hours.ago)
end
verification(enabled, status: "pass")

failing = library.consumers.find_or_create_by!(repository: ledger, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.2.0", direct: true, state: "setup_failed", configuration_key: SecureRandom.uuid,
    command: "bin/rails test test/models")
end
verification(failing, status: "incomplete", reason: "setup_failed", detail: "Bundler::GemNotFound: Could not find gem 'ledger-core' in locally installed gems")

library.consumers.find_or_create_by!(repository: admin_panel, lockfile: "engines/admin/Gemfile.lock") do |consumer|
  consumer.assign_attributes(locked_version: "3.4.1", direct: false)
end

northwind = installation_for(github_id: 9_100_002, login: "northwind", kind: "user", installation_id: 9_200_002)
shop = repository_in(northwind, github_id: 9_300_010, name: "shop", private: true)
enrollment = pricing.producer_enrollments.find_or_create_by!(consumer_github_id: shop.github_id) do |record|
  record.assign_attributes(producer_account: acme.account, producer_name: "pricing", consumer_account: northwind.account,
    lockfile: "Gemfile.lock", producer_approved_at: 1.day.ago, consumer_approved_at: 1.day.ago, consented_visibility: "private")
end
external = library.consumers.find_or_create_by!(repository: shop, lockfile: "Gemfile.lock") do |consumer|
  consumer.assign_attributes(enrollment:, locked_version: "3.4.0", direct: true, state: "enabled", configuration_key: SecureRandom.uuid,
    command: "bundle exec rspec")
end

contoso = GitHubAccount.find_or_create_by!(github_id: 9_100_003) { it.assign_attributes(login: "contoso", kind: "organization") }
pricing.producer_enrollments.find_or_create_by!(consumer_account: contoso, consumer_github_id: nil) do |record|
  record.assign_attributes(producer_account: acme.account, producer_name: "pricing", producer_approved_at: 3.hours.ago)
end

{ 30 => "success", 31 => "failure", 32 => nil }.each do |number, conclusion|
  next if library.comparisons.exists?(number:)

  comparison = library.comparisons.create!(number:, base_sha: SecureRandom.hex(20), head_sha: SecureRandom.hex(20), merge_sha: SecureRandom.hex(20),
    status: conclusion ? "completed" : "running", conclusion:, completed_at: (Time.current if conclusion), created_at: (33 - number).hours.ago)
  [ [ enabled, false ], [ external, true ] ].each do |consumer, advisory|
    status = conclusion.nil? ? "pending" : (conclusion == "failure" && !advisory ? "regression" : "pass")
    attempt = { "artifact" => "f" * 64, "installed" => "f" * 64, "dependencies" => "d" * 64, "status" => "pass" }
    failed = attempt.merge("status" => "fail", "failure" => "Checkout applies the discount once expected 18.00 got 17.99")
    evidence = status == "pending" ? {} : { "base" => [ attempt ], "candidate" => status == "regression" ? [ failed, failed ] : [ attempt ] }
    comparison.executions.create!(kind: "comparison", consumer:, advisory:, configuration_key: consumer.configuration_key, command: consumer.command,
      locked_version: consumer.locked_version, base_sha: comparison.base_sha, candidate_sha: comparison.merge_sha, consumer_sha: SecureRandom.hex(20),
      workflow_run_id: rand(10**9), status:, evidence:, finished_at: (Time.current unless status == "pending"))
  end
end

puts "Seeded demo data. Sign in as #{demo.login} with bin/rails commitkin:pr_media:session_cookie."
