require "test_helper"

class GitHubSyncTaskTest < ActiveSupport::TestCase
  setup do
    Rails.application.load_tasks unless defined?(Rake::Task) && Rake::Task.task_defined?("commitkin:github:sync")
    @task = Rake::Task["commitkin:github:sync"]
    @task.reenable
  end

  test "records every installation GitHub reports and its repositories" do
    stub_request(:get, "https://api.github.com/app/installations").with(query: { per_page: "100" })
      .to_return_json(body: [ { id: 555, account: { id: 777, login: "recovered", type: "Organization" }, suspended_at: nil } ])
    stub_request(:post, "https://api.github.com/app/installations/555/access_tokens").to_return_json(body: { token: "t" })
    stub_request(:get, "https://api.github.com/installation/repositories").with(query: { per_page: "100" })
      .to_return_json(body: { repositories: [ { id: 888, name: "app", private: false, default_branch: "main" } ] })

    output = capture_io { @task.invoke }.first

    installation = GitHubInstallation.find_by!(github_id: 555)
    assert_equal "recovered", installation.account.login
    assert_equal [ "app" ], installation.repositories.pluck(:name)
    assert_includes output, "recovered: 1 repositories"
  end
end
