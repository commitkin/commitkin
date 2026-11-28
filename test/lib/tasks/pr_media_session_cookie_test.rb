require "test_helper"

class PrMediaSessionCookieTest < ActionDispatch::IntegrationTest
  setup do
    Rails.application.load_tasks unless defined?(Rake::Task) && Rake::Task.task_defined?("commitkin:pr_media:session_cookie")
    @task = Rake::Task["commitkin:pr_media:session_cookie"]
    @task.reenable
    stub_visible_repositories
  end

  test "prints a cookie that signs in as the seeded user in development" do
    user = users(:one)
    user.update!(github_id: 14_007, installations_synced_at: 2.hours.ago)

    cookie = JSON.parse(in_development { capture_io { @task.invoke }.first })
    cookies[cookie.fetch("name")] = cookie.fetch("value")

    assert_no_enqueued_jobs only: UserInstallationsSyncJob do
      get installations_path
    end
    assert_response :success
    assert_equal user, Session.find_by!(user_agent: "PR media capture").user
  end

  test "refuses to run outside development" do
    assert_no_difference -> { Session.count } do
      assert_raises(SystemExit) { capture_io { @task.invoke } }
    end
  end

  private
    def in_development
      environment = Rails.env
      Rails.env = "development"
      yield
    ensure
      Rails.env = environment
    end
end
